import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import net from "net";
import {
  configFilePath,
  isLoopbackHost,
  parseProxyConfig,
  PROXY_RELAY_MOVED_MESSAGE,
  PROXY_TURNED_OFF_MESSAGE,
  PROXY_TURNED_ON_MESSAGE,
  PROXY_WINDOWS_MESSAGE,
  ProxyError,
  ProxyGate,
  recorderConfigDir,
  type WindowsRoute,
} from "./proxy-gate";
import type { ProxyStatus } from "../../../shared/types";

// The desktop app's own requests follow Recorder's proxy: through the daemon's
// relay while it is on, never direct, and this computer always directly.

describe("where the daemon keeps its files", () => {
  test("follows Go's os.UserConfigDir per OS", () => {
    expect(configFilePath({}, "darwin", "/Users/a")).toBe(
      "/Users/a/Library/Application Support/vodlabs/recorder/config.toml",
    );
    expect(configFilePath({ XDG_CONFIG_HOME: "/x" }, "linux", "/home/a")).toBe("/x/vodlabs/recorder/config.toml");
    expect(configFilePath({ XDG_CONFIG_HOME: "rel" }, "linux", "/home/a")).toBe(
      "/home/a/.config/vodlabs/recorder/config.toml",
    );
    expect(configFilePath({ APPDATA: "C:\\Users\\a\\AppData\\Roaming" }, "win32", "C:\\Users\\a")).toBe(
      "C:\\Users\\a\\AppData\\Roaming\\vodlabs\\recorder\\config.toml",
    );
    expect(configFilePath({}, "win32", "C:\\Users\\a")).toBe(
      "C:\\Users\\a\\AppData\\Roaming\\vodlabs\\recorder\\config.toml",
    );
  });

  test("honours VLREC_CONFIG_DIR and VLREC_CONFIG_FILE", () => {
    expect(recorderConfigDir({ VLREC_CONFIG_DIR: " /p " }, "darwin", "/Users/a")).toBe("/p");
    expect(configFilePath({ VLREC_CONFIG_DIR: "/p" }, "darwin", "/Users/a")).toBe("/p/config.toml");
    expect(configFilePath({ VLREC_CONFIG_DIR: "/p", VLREC_CONFIG_FILE: "/c.toml" }, "darwin", "/u")).toBe("/c.toml");
  });
});

describe("parseProxyConfig", () => {
  test("reads [proxy]", () => {
    expect(parseProxyConfig("[proxy]\nenabled = true\nrelay_port = 41234\n")).toEqual({
      enabled: true,
      relayPort: 41234,
    });
    expect(parseProxyConfig("[proxy]\nenabled = false\n")).toEqual({ enabled: false, relayPort: 0 });
    expect(parseProxyConfig("[web]\nenabled = true\n")).toEqual({ enabled: false, relayPort: 0 });
    expect(parseProxyConfig("")).toEqual({ enabled: false, relayPort: 0 });
  });

  test("still finds the setting in a file Bun can't parse", () => {
    const broken = "[web]\nenabled = true\nport = = 2\n[proxy] # mine\nenabled = true # on\nrelay_port = 5\n";
    expect(parseProxyConfig(broken)).toEqual({ enabled: true, relayPort: 5 });
    expect(parseProxyConfig("[web]\nenabled = true\nx = = 1\n")).toEqual({ enabled: false, relayPort: 0 });
  });
});

test("isLoopbackHost", () => {
  for (const h of ["localhost", "LOCALHOST.", "app.localhost", "127.0.0.1", "127.9.9.9", "[::1]", "::1", "[::ffff:7f00:1]"]) {
    expect(isLoopbackHost(h)).toBe(true);
  }
  for (const h of ["example.com", "10.0.0.1", "128.0.0.1", "localhost.example.com", "[::2]", "0.0.0.0"]) {
    expect(isLoopbackHost(h)).toBe(false);
  }
  // URL normalises these before the check sees them.
  expect(isLoopbackHost(new URL("http://127.1/").hostname)).toBe(true);
  expect(isLoopbackHost(new URL("http://[::ffff:127.0.0.1]/").hostname)).toBe(true);
});

// A stand-in relay that records each request head and answers with reply.
type FakeRelay = { port: number; heads: string[]; close: () => void };
async function fakeRelay(reply: string): Promise<FakeRelay> {
  const heads: string[] = [];
  const srv = net.createServer((c) => {
    let buf = "";
    c.on("data", (d) => {
      buf += d.toString("latin1");
      const end = buf.indexOf("\r\n\r\n");
      if (end >= 0) {
        heads.push(buf.slice(0, end));
        c.end(reply);
      }
    });
  });
  await new Promise<void>((r) => srv.listen(0, "127.0.0.1", () => r()));
  return { port: (srv.address() as net.AddressInfo).port, heads, close: () => srv.close() };
}

const KEY = "ab".repeat(32);
const ON: ProxyStatus = { enabled: true, state: "ok" };

describe("ProxyGate", () => {
  let files: Map<string, string>;
  let gate: ProxyGate;
  let relays: FakeRelay[];
  const CONFIG = "/cfg/config.toml";
  const KEYFILE = "/cfg/proxy-relay.key";

  beforeEach(() => {
    files = new Map([[KEYFILE, KEY + "\n"]]);
    relays = [];
    gate = new ProxyGate({
      env: { VLREC_CONFIG_DIR: "/cfg" },
      platform: "linux",
      home: "/home/a",
      readFile: (p) => {
        const v = files.get(p);
        if (v === "EACCES") throw new Error("EACCES");
        return v ?? null;
      },
    });
  });
  afterEach(() => {
    for (const r of relays) r.close();
  });

  async function relay(reply: string): Promise<FakeRelay> {
    const r = await fakeRelay(reply);
    relays.push(r);
    return r;
  }

  test("is off with no config.toml and no status", () => {
    expect(gate.on()).toBe(false);
    expect(gate.route()).toEqual({ kind: "off" });
  });

  test("is on when config.toml or the daemon says so", () => {
    files.set(CONFIG, "[proxy]\nenabled = true\n");
    expect(gate.on()).toBe(true);
    files.set(CONFIG, "[proxy]\nenabled = false\n");
    expect(gate.on()).toBe(false);
    gate.setStatus(ON);
    expect(gate.on()).toBe(true);
  });

  test("an unreadable config.toml counts as on", () => {
    files.set(CONFIG, "EACCES");
    expect(gate.on()).toBe(true);
    expect(gate.route()).toMatchObject({ kind: "blocked" });
  });

  test("an unreadable config.toml keeps the last answer", () => {
    files.set(CONFIG, "[proxy]\nenabled = false\n");
    expect(gate.on()).toBe(false);
    files.set(CONFIG, "EACCES");
    expect(gate.on()).toBe(false);
  });

  test("routes through the relay the daemon reports, with the key", () => {
    gate.setStatus({ ...ON, relay: "127.0.0.1:4100" });
    expect(gate.route()).toEqual({ kind: "relay", url: `http://recorder:${KEY}@127.0.0.1:4100` });
  });

  test("uses config.toml's relay port before the daemon reports", () => {
    files.set(CONFIG, "[proxy]\nenabled = true\nrelay_port = 4200\n");
    expect(gate.route()).toEqual({ kind: "relay", url: `http://recorder:${KEY}@127.0.0.1:4200` });
  });

  test("blocks when the relay is down, elsewhere, or its key is missing", () => {
    gate.setStatus({ ...ON, relay_error: "address in use" });
    expect(gate.route()).toEqual({
      kind: "blocked",
      reason: "Recorder's proxy relay isn't running: address in use",
    });
    gate.setStatus({ ...ON, relay: "10.0.0.2:4100" });
    expect(gate.route().kind).toBe("blocked");
    gate.setStatus({ ...ON, relay: "127.0.0.1:4100" });
    files.delete(KEYFILE);
    expect(gate.route().kind).toBe("blocked");
    files.set(CONFIG, "[proxy]\nenabled = true\n");
    gate.setStatus(null);
    files.set(KEYFILE, KEY);
    expect(gate.route().kind).toBe("blocked"); // no port known
  });

  test("tunnels https through the relay and presents the key", async () => {
    const r = await relay("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
    gate.setStatus({ ...ON, relay: `127.0.0.1:${r.port}` });
    // A 502 without the relay's mark is the destination's answer.
    const res = await gate.fetch("https://downloads.invalid/a.tar.gz");
    expect(res.status).toBe(502);
    expect(r.heads).toHaveLength(1);
    expect(r.heads[0]).toStartWith("CONNECT downloads.invalid:443 HTTP/1.1");
    const auth = /Proxy-Authorization: Basic (\S+)/.exec(r.heads[0])?.[1];
    expect(atob(auth!)).toBe(`recorder:${KEY}`);
  });

  test("turns the relay's own refusals into a ProxyError", async () => {
    const msg = "can't reach the proxy at p.example:1080";
    const r = await relay(
      `HTTP/1.1 502 Bad Gateway\r\nProxy-Status: recorder\r\nContent-Length: ${msg.length}\r\nConnection: close\r\n\r\n${msg}`,
    );
    gate.setStatus({ ...ON, relay: `127.0.0.1:${r.port}` });
    const err = await gate.fetch("https://downloads.invalid/").catch((e) => e);
    expect(err).toBeInstanceOf(ProxyError);
    expect(err.message).toBe(`Recorder's proxy: ${msg}`);
  });

  test("a relay that isn't listening fails instead of going direct", async () => {
    const r = await relay("");
    r.close();
    gate.setStatus({ ...ON, relay: `127.0.0.1:${r.port}` });
    const err = await gate.fetch("https://downloads.invalid/").catch((e) => e);
    expect(err).toBeInstanceOf(ProxyError);
    expect(err.message).toStartWith("through Recorder's proxy:");
  });

  test("refuses everything but https while on, and blocked routes outright", async () => {
    const r = await relay("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n");
    gate.setStatus({ ...ON, relay: `127.0.0.1:${r.port}` });
    await expect(gate.fetch("http://downloads.invalid/")).rejects.toThrow(/only https/);
    gate.setStatus({ ...ON, relay_error: "boom" });
    await expect(gate.fetch("https://downloads.invalid/")).rejects.toBeInstanceOf(ProxyError);
    expect(r.heads).toHaveLength(0);
  });

  test("reaches this computer directly, whatever the route", async () => {
    using srv = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => new Response("local") });
    gate.setStatus({ ...ON, relay_error: "down" });
    expect(await (await gate.fetch(`http://127.0.0.1:${srv.port}/`)).text()).toBe("local");
    expect(await (await gate.fetch(`http://localhost:${srv.port}/`)).text()).toBe("local");
  });

  test("aborts requests in flight when it turns on or off, and tells listeners", async () => {
    // A relay that never answers holds the request open.
    const r = await relay("");
    r.close();
    const holding = net.createServer(() => {});
    await new Promise<void>((ok) => holding.listen(0, "127.0.0.1", () => ok()));
    const port = (holding.address() as net.AddressInfo).port;
    try {
      const seen: boolean[] = [];
      gate.onChange((on) => seen.push(on));
      gate.setStatus({ ...ON, relay: `127.0.0.1:${port}` });
      const pending = gate.fetch("https://downloads.invalid/").catch((e) => e);
      await Bun.sleep(50);
      gate.setStatus({ enabled: false, state: "off" });
      const err = await pending;
      expect(err).toBeInstanceOf(ProxyError);
      expect(err.message).toBe("Recorder's proxy was turned off");
      await Promise.resolve();
      expect(seen).toEqual([false]);
    } finally {
      holding.close();
    }
  });
});

describe("ProxyGate's windows", () => {
  let files: Map<string, string>;
  let gate: ProxyGate;
  let given: number[];
  const CONFIG = "C:\\cfg\\config.toml";
  // A native wrapper that takes any port.
  const give = (port: number) => {
    given.push(port);
    return true;
  };

  beforeEach(() => {
    files = new Map([["C:\\cfg\\proxy-relay.key", KEY]]);
    given = [];
    gate = new ProxyGate({
      env: { VLREC_CONFIG_DIR: "C:\\cfg" },
      platform: "win32",
      home: "C:\\Users\\a",
      readFile: (p) => files.get(p) ?? null,
    });
  });

  const open: WindowsRoute = { refused: null, stale: false, supported: true };

  test("can't use the proxy where the wrapper can't give it, and close when it turns on", () => {
    gate.startWindows(null);
    expect(gate.windows()).toEqual({ refused: null, stale: false, supported: false });
    gate.setStatus({ ...ON, relay: "127.0.0.1:4200" });
    expect(gate.windows()).toEqual({ refused: PROXY_WINDOWS_MESSAGE, stale: true, supported: false });
  });

  test("take the relay when the proxy is on at launch, and stay open while it stays there", () => {
    files.set(CONFIG, "[proxy]\nenabled = true\nrelay_port = 4200\n");
    gate.startWindows(give);
    expect(given).toEqual([4200]);
    expect(gate.windows()).toEqual(open);
    gate.setStatus({ ...ON, relay: "127.0.0.1:4200" });
    expect(gate.windows()).toEqual(open);
    // Down for a moment: new windows wait, open ones fail by themselves.
    gate.setStatus({ ...ON, relay_error: "address in use" });
    expect(gate.windows()).toEqual({
      refused: "Recorder's proxy relay isn't running: address in use",
      stale: false,
      supported: true,
    });
    gate.setStatus({ ...ON, relay: "127.0.0.1:4300" });
    expect(gate.windows()).toEqual({ refused: PROXY_RELAY_MOVED_MESSAGE, stale: true, supported: true });
    files.set(CONFIG, "[proxy]\nenabled = false\nrelay_port = 4200\n");
    gate.setStatus({ enabled: false, state: "off" });
    expect(gate.windows()).toEqual({ refused: PROXY_TURNED_OFF_MESSAGE, stale: true, supported: true });
  });

  test("connect directly when the proxy is off at launch, and close when it turns on", () => {
    files.set(CONFIG, "[proxy]\nenabled = false\nrelay_port = 4200\n");
    gate.startWindows(give);
    expect(given).toEqual([0]);
    expect(gate.windows()).toEqual(open);
    gate.setStatus({ ...ON, relay: "127.0.0.1:4200" });
    expect(gate.windows()).toEqual({ refused: PROXY_TURNED_ON_MESSAGE, stale: true, supported: true });
  });

  test("connect directly when the proxy is on at launch but its relay never had a port", () => {
    files.set(CONFIG, "[proxy]\nenabled = true\n");
    gate.startWindows(give);
    expect(given).toEqual([0]);
    expect(gate.windows()).toEqual({ refused: PROXY_TURNED_ON_MESSAGE, stale: true, supported: true });
  });

  test("count as unable to use the proxy when the wrapper refuses it", () => {
    files.set(CONFIG, "[proxy]\nenabled = true\nrelay_port = 4200\n");
    gate.startWindows((port) => {
      given.push(port);
      return port === 0;
    });
    expect(given).toEqual([4200, 0]);
    expect(gate.windows()).toEqual({ refused: PROXY_WINDOWS_MESSAGE, stale: true, supported: false });
    gate.startWindows(() => {
      throw new Error("no such symbol");
    });
    expect(gate.windows().supported).toBe(false);
  });

  test("tell listeners when they change", async () => {
    files.set(CONFIG, "[proxy]\nenabled = true\nrelay_port = 4200\n");
    gate.startWindows(give);
    const seen: WindowsRoute[] = [];
    gate.onWindowsChange((w) => seen.push(w));
    gate.setStatus({ ...ON, relay: "127.0.0.1:4200" });
    gate.setStatus({ ...ON, relay: "127.0.0.1:4300" });
    await Promise.resolve();
    expect(seen).toEqual([{ refused: PROXY_RELAY_MOVED_MESSAGE, stale: true, supported: true }]);
  });
});
