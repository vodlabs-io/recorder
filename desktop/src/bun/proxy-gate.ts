// Recorder's proxy, as the desktop app's own connections follow it. The daemon
// owns the setting: this side reads it from config.toml (so it holds before the
// daemon is up) and from the daemon's daemon.proxy status, and counts the proxy
// on when either says so. While it is on, the app's requests go through the
// daemon's relay on 127.0.0.1 or fail; they never go direct. This computer is
// always reached directly.
//
// The app's windows take the proxy only when they are created, and where the
// platform allows: the setting at launch decides it for the app's life (see
// startWindows). A window that would connect another way than the setting now
// says stays closed.

import { readFileSync } from "fs";
import { homedir } from "os";
import { posix, win32 } from "path";
import type { ProxyStatus } from "../../../shared/types";

// The username the relay key is presented under (any is accepted).
const RELAY_USER = "recorder";
const KEY_FILE = "proxy-relay.key";
// Requests remembered for aborting when the proxy turns on or off. The app
// makes few, so older ones have long finished.
const MAX_TRACKED = 32;

// Shown where the app would open a window that can't use the proxy.
export const PROXY_WINDOWS_MESSAGE =
  "Recorder's proxy is on, and this app's sign-in and page windows can't use it yet, so they stay closed. " +
  "Turn the proxy off in Settings › Network to use them.";
export const PROXY_TURNED_ON_MESSAGE =
  "Recorder's proxy was turned on after Recorder started, so its sign-in and page windows stay closed. " +
  "Quit Recorder and open it again to use them through the proxy.";
export const PROXY_TURNED_OFF_MESSAGE =
  "Recorder's proxy was turned off after Recorder started, so its sign-in and page windows stay closed. " +
  "Quit Recorder and open it again to use them.";
export const PROXY_RELAY_MOVED_MESSAGE =
  "Recorder's proxy relay moved to another port after Recorder started, so its sign-in and page windows stay closed. " +
  "Quit Recorder and open it again to use them.";

export class ProxyError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ProxyError";
  }
}

export type ProxyRoute =
  | { kind: "off" }
  | { kind: "relay"; url: string }
  | { kind: "blocked"; reason: string };

export type ProxyConfig = { enabled: boolean; relayPort: number };

// Whether the app's windows may open now (refused is null), whether the open
// ones must close because they connect another way than the setting says, and
// whether this platform's windows can use the proxy at all.
export type WindowsRoute = { refused: string | null; stale: boolean; supported: boolean };

// Gives the windows created from now on the relay on this port as their proxy,
// or none for 0, and reports whether it was taken.
export type GiveWindowsProxy = (port: number) => boolean;

type Env = Record<string, string | undefined>;

export type ProxyGateDeps = {
  env: Env;
  platform: NodeJS.Platform;
  home: string;
  // Returns the file's text, null when it doesn't exist; throws otherwise.
  readFile: (path: string) => string | null;
};

// pathsOn is the path syntax of platform, whatever this computer's.
function pathsOn(platform: NodeJS.Platform) {
  return platform === "win32" ? win32 : posix;
}

// userConfigDir mirrors Go's os.UserConfigDir.
export function userConfigDir(env: Env, platform: NodeJS.Platform, home: string): string {
  const { isAbsolute, join } = pathsOn(platform);
  switch (platform) {
    case "darwin":
      return join(home, "Library", "Application Support");
    case "win32":
      return env.APPDATA || join(home, "AppData", "Roaming");
    default: {
      const xdg = env.XDG_CONFIG_HOME;
      return xdg && isAbsolute(xdg) ? xdg : join(home, ".config");
    }
  }
}

// recorderConfigDir is where the daemon keeps config.toml and the relay key
// (vlconfig.DefaultFilePath).
export function recorderConfigDir(env: Env, platform: NodeJS.Platform, home: string): string {
  return env.VLREC_CONFIG_DIR?.trim() || pathsOn(platform).join(userConfigDir(env, platform, home), "vodlabs", "recorder");
}

// configFilePath is the config.toml the daemon reads when the app starts it.
export function configFilePath(env: Env, platform: NodeJS.Platform, home: string): string {
  return env.VLREC_CONFIG_FILE?.trim() || pathsOn(platform).join(recorderConfigDir(env, platform, home), "config.toml");
}

function validPort(v: unknown): number {
  const n = typeof v === "number" ? v : Number(v);
  return Number.isInteger(n) && n > 0 && n < 65536 ? n : 0;
}

// parseProxyConfig reads [proxy] out of config.toml's text. Text Bun can't
// parse is scanned for the table by line, so a file only the daemon
// understands still turns the proxy on here.
export function parseProxyConfig(text: string): ProxyConfig {
  try {
    const doc = Bun.TOML.parse(text) as { proxy?: { enabled?: unknown; relay_port?: unknown } };
    const p = doc.proxy ?? {};
    return { enabled: p.enabled === true, relayPort: validPort(p.relay_port) };
  } catch {
    return scanProxyConfig(text);
  }
}

function scanProxyConfig(text: string): ProxyConfig {
  const out: ProxyConfig = { enabled: false, relayPort: 0 };
  let inProxy = false;
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.replace(/#.*$/, "").trim();
    if (line.startsWith("[")) {
      inProxy = /^\[\s*proxy\s*\]$/.test(line);
      continue;
    }
    const m = /^(?:proxy\.)?(enabled|relay_port)\s*=\s*(\S+)$/.exec(line);
    if (!m || (!inProxy && !line.startsWith("proxy."))) continue;
    if (m[1] === "enabled") out.enabled = m[2] === "true";
    else out.relayPort = validPort(m[2]);
  }
  return out;
}

// isLoopbackHost reports whether host names this computer (appproxy.IsLoopback).
export function isLoopbackHost(host: string): boolean {
  const h = host.replace(/^\[|\]$/g, "").replace(/\.$/, "").toLowerCase();
  if (h === "localhost" || h.endsWith(".localhost") || h === "::1") return true;
  if (/^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h)) return true;
  // An IPv4-mapped 127.x address, as written or as URL serializes it.
  return /^::ffff:(127\.\d{1,3}\.\d{1,3}\.\d{1,3}|7f[0-9a-f]{2}:[0-9a-f]{1,4})$/.test(h);
}

// relayAddress checks that addr is host:port on this computer.
function relayAddress(addr: string): string | null {
  const m = /^(.*):(\d+)$/.exec(addr.trim());
  if (!m || !isLoopbackHost(m[1]) || !validPort(m[2])) return null;
  return addr.trim();
}

export class ProxyGate {
  private status: ProxyStatus | null = null;
  // The last config.toml that could be read, for when a read fails.
  private config: ProxyConfig | null = null;
  private wasOn: boolean | null = null;
  // The relay port this launch's windows were given, 0 for none, and whether
  // this platform's windows can be given one at all.
  private windowsPort = 0;
  private windowsSupported = false;
  private lastWindows: WindowsRoute | null = null;
  private readonly listeners = new Set<(on: boolean) => void>();
  private readonly windowsListeners = new Set<(w: WindowsRoute) => void>();
  private readonly inflight = new Set<AbortController>();
  private readonly deps: ProxyGateDeps;

  constructor(deps: Partial<ProxyGateDeps> = {}) {
    this.deps = {
      env: deps.env ?? process.env,
      platform: deps.platform ?? process.platform,
      home: deps.home ?? homedir(),
      readFile: deps.readFile ?? readIfExists,
    };
  }

  private path(name: "config" | "key"): string {
    const { env, platform, home } = this.deps;
    return name === "config"
      ? configFilePath(env, platform, home)
      : pathsOn(platform).join(recorderConfigDir(env, platform, home), KEY_FILE);
  }

  // readConfig reads config.toml. One that can't be read keeps the last answer,
  // or counts as on when there is none.
  private readConfig(): ProxyConfig | { error: string } {
    try {
      const text = this.deps.readFile(this.path("config"));
      this.config = text === null ? { enabled: false, relayPort: 0 } : parseProxyConfig(text);
    } catch (err) {
      if (!this.config) return { error: `can't read ${this.path("config")}: ${errorText(err)}` };
    }
    return this.config!;
  }

  // setStatus takes the daemon's daemon.proxy status.
  setStatus(status: ProxyStatus | null): void {
    this.status = status;
    this.on();
  }

  // on reports whether the app's connections must go through the proxy.
  on(): boolean {
    const cfg = this.readConfig();
    const on = "error" in cfg || cfg.enabled || this.status?.enabled === true;
    if (this.wasOn !== null && on !== this.wasOn) this.changed(on);
    this.wasOn = on;

    const w = this.windowsFor(on, cfg);
    const last = this.lastWindows;
    this.lastWindows = w;
    if (last && (last.refused !== w.refused || last.stale !== w.stale || last.supported !== w.supported)) {
      for (const cb of this.windowsListeners) {
        queueMicrotask(() => {
          try {
            cb(w);
          } catch (err) {
            console.error("[proxy] listener failed:", err);
          }
        });
      }
    }
    return on;
  }

  // startWindows settles the proxy of the windows this launch creates: the
  // relay when the proxy is on, none when off. Call it once, before the first
  // window: WebView2 fixes a window's proxy when it creates its browser, and
  // one created for a profile already in use must match the first. give is
  // null where windows can't be given a proxy.
  startWindows(give: GiveWindowsProxy | null): void {
    this.windowsSupported = false;
    this.windowsPort = 0;
    if (give) {
      try {
        const cfg = this.readConfig();
        const port = !("error" in cfg) && cfg.enabled ? cfg.relayPort : 0;
        if (give(port)) {
          this.windowsSupported = true;
          this.windowsPort = port;
          if (port) console.log(`[proxy] the app's windows go through Recorder's proxy relay on port ${port}`);
        } else if (port) {
          give(0);
        }
      } catch (err) {
        console.error("[proxy] can't give windows the proxy:", err);
      }
    }
    this.lastWindows = null;
    this.on();
  }

  // windows reports whether the app's windows may open now.
  windows(): WindowsRoute {
    this.on();
    return this.lastWindows!;
  }

  private windowsFor(on: boolean, cfg: ProxyConfig | { error: string }): WindowsRoute {
    const port = this.windowsPort;
    const supported = this.windowsSupported;
    const refuse = (refused: string, stale: boolean): WindowsRoute => ({ refused, stale, supported });
    if (!on) return port ? refuse(PROXY_TURNED_OFF_MESSAGE, true) : { refused: null, stale: false, supported };
    if (!port) return refuse(supported ? PROXY_TURNED_ON_MESSAGE : PROXY_WINDOWS_MESSAGE, true);
    const relay = this.relayAddr(cfg);
    if ("blocked" in relay) return refuse(relay.blocked, false);
    if (!relay.addr.endsWith(`:${port}`)) return refuse(PROXY_RELAY_MOVED_MESSAGE, true);
    return { refused: null, stale: false, supported };
  }

  // relayAddr is where the relay listens, by the daemon's status or else
  // config.toml.
  private relayAddr(cfg: ProxyConfig | { error: string }): { addr: string } | { blocked: string } {
    const st = this.status;
    if (st?.enabled) {
      if (!st.relay) {
        return { blocked: `Recorder's proxy relay isn't running${st.relay_error ? `: ${st.relay_error}` : ""}` };
      }
      const addr = relayAddress(st.relay);
      if (addr) return { addr };
    } else if ("error" in cfg) {
      return { blocked: cfg.error };
    } else if (cfg.relayPort) {
      return { addr: `127.0.0.1:${cfg.relayPort}` };
    }
    return { blocked: "Recorder's proxy relay isn't running" };
  }

  route(): ProxyRoute {
    if (!this.on()) return { kind: "off" };
    const cfg = this.readConfig();
    if ("error" in cfg) return { kind: "blocked", reason: cfg.error };
    const relay = this.relayAddr(cfg);
    if ("blocked" in relay) return { kind: "blocked", reason: relay.blocked };
    const addr = relay.addr;

    let key: string | null;
    try {
      key = this.deps.readFile(this.path("key"))?.trim() || null;
    } catch (err) {
      return { kind: "blocked", reason: `can't read the proxy relay's key: ${errorText(err)}` };
    }
    if (!key) return { kind: "blocked", reason: "Recorder's proxy relay isn't running" };
    return { kind: "relay", url: `http://${RELAY_USER}:${encodeURIComponent(key)}@${addr}` };
  }

  // onChange calls cb whenever the proxy turns on or off.
  onChange(cb: (on: boolean) => void): () => void {
    this.listeners.add(cb);
    return () => this.listeners.delete(cb);
  }

  // onWindowsChange calls cb whenever windows() changes.
  onWindowsChange(cb: (w: WindowsRoute) => void): () => void {
    this.windowsListeners.add(cb);
    return () => this.windowsListeners.delete(cb);
  }

  private changed(on: boolean): void {
    // Nothing started under the old route carries on under the new one.
    for (const c of this.inflight) c.abort(new ProxyError("Recorder's proxy was turned " + (on ? "on" : "off")));
    this.inflight.clear();
    for (const cb of this.listeners) {
      queueMicrotask(() => {
        try {
          cb(on);
        } catch (err) {
          console.error("[proxy] listener failed:", err);
        }
      });
    }
  }

  // fetch is fetch(), routed by the proxy setting.
  async fetch(input: string | URL, init: RequestInit = {}): Promise<Response> {
    const url = new URL(String(input));
    if (isLoopbackHost(url.hostname)) return fetch(url, init);

    const route = this.route();
    if (route.kind === "blocked") throw new ProxyError(route.reason);
    if (route.kind === "relay" && url.protocol !== "https:") {
      throw new ProxyError(`only https goes through Recorder's proxy, not ${url.protocol}`);
    }

    const ctl = new AbortController();
    this.inflight.add(ctl);
    if (this.inflight.size > MAX_TRACKED) {
      this.inflight.delete(this.inflight.values().next().value!);
    }
    const signal = init.signal ? AbortSignal.any([init.signal, ctl.signal]) : ctl.signal;
    let res: Response;
    try {
      res = await fetch(url, {
        ...init,
        signal,
        ...(route.kind === "relay" ? { proxy: route.url } : {}),
      });
    } catch (err) {
      this.inflight.delete(ctl);
      if (route.kind === "relay" && !(err instanceof ProxyError)) {
        throw new ProxyError(`through Recorder's proxy: ${errorText(err)}`);
      }
      throw err;
    }
    // The relay marks its own refusals; anything else is the destination's.
    if (route.kind === "relay" && res.headers.get("proxy-status")?.trim().toLowerCase() === "recorder") {
      this.inflight.delete(ctl);
      const why = (await res.text().catch(() => "")).trim() || `HTTP ${res.status}`;
      throw new ProxyError(`Recorder's proxy: ${why}`);
    }
    return res;
  }
}

function readIfExists(path: string): string | null {
  try {
    return readFileSync(path, "utf8");
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === "ENOENT") return null;
    throw err;
  }
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

const gate = new ProxyGate();

export const proxyOn = (): boolean => gate.on();
export const setProxyStatus = (s: ProxyStatus | null): void => gate.setStatus(s);
export const onProxyChange = (cb: (on: boolean) => void): (() => void) => gate.onChange(cb);
export const onProxyWindowsChange = (cb: (w: WindowsRoute) => void): (() => void) => gate.onWindowsChange(cb);
export const startProxyWindows = (give: GiveWindowsProxy | null): void => gate.startWindows(give);
export const proxyWindows = (): WindowsRoute => gate.windows();
export const proxiedFetch = (input: string | URL, init?: RequestInit): Promise<Response> =>
  gate.fetch(input, init);

// refusedByProxy is why a window can't open now, or null when it can.
export function refusedByProxy(): string | null {
  return gate.windows().refused;
}
