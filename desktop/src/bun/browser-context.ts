// Browser-context request executor (desktop only).
//
// Some login-restricted streams (TikTok 18+/private) only return stream data to
// requests carrying the platform's own JS-computed signature (webmssdk's
// X-Gnarly). The daemon asks us (over LOCAL NATS, PLATFORM_BROWSERFETCH_SUBJECT)
// to run the request inside the platform's login webview, where the platform's
// own JS signs it and the browser attaches its own cookies.
//
// Others (RPLAY) answer only requests carrying a pass that the site's own page
// earns from a bot check. Such a request names the site's page to run from
// (host_origin + host_page), asks for the page's window to be ordered in, since
// the check does not run in a hidden one (render), and names where the page
// keeps the pass (stored_header), which is then sent from the page.
//
// PRIVACY: the request runs with the webview's own cookies; nothing here talks to
// the vodlabs cloud, and no cookie value is read out.
//
// Result channel: executeJavascript is fire-and-forget, so the injected code
// posts the response back over the view's own event bridge as a host-message
// event (as the stream sniffer does), tagged with the request's id. Not through
// the cookie jar: every Session.cookies.get() leaks a native copy of the
// partition's whole jar (Electrobun 2.0.7 strdup()s it and the SDK never frees
// it), so polling the jar for a result grows the app by gigabytes over a run of
// timeouts (#227).
//
// Lifecycle: one hidden window + view per partition, reused and parked on
// about:blank between requests, which are serialised, and closed once idle. A rendered request orders
// the window in for its duration only. The background login refresh borrows the
// same view via withLoginView.

import { BrowserWindow, BrowserView, Screen } from "electrobun/main";
import type { DaemonSession } from "../../../shared/daemon/session";
import {
  PLATFORM_BROWSERFETCH_READY_SUBJECT,
  PLATFORM_BROWSERFETCH_SUBJECT,
  Subjects,
} from "../../../shared/daemon/subjects";
import type { PlatformInfo } from "../../../shared/types";
import { createPartitionedWindow } from "./partitioned-window";
import { refusedByProxy } from "./proxy-gate";
import { MUTE_MEDIA, muteWebview } from "./webview-mute";
import { keepOffTaskbar } from "./win-taskbar";

type BrowserFetchRequest = {
  platform: string;
  url: string;
  method?: string;
  body?: string;
  timeout_ms?: number;
  // extractor_regex, when set, is applied to the response body IN-PAGE before
  // relaying, so a large HTML page is trimmed to just the matched block (capture
  // group 1 if present) instead of chunking the whole page through the cookie
  // relay. Supplied by the cloud; compiled here by the page's JS engine.
  extractor_regex?: string;
  // host_page, when set, is the path of the document on the URL's own origin the
  // request runs from: a bare page of the origin, for a request nothing in-page
  // has to sign. Nothing is then waited for, and headers are sent with it.
  host_page?: string;
  headers?: Record<string, string>;
  // host_origin, with host_page, is the origin of that page when it is a
  // parent domain of the URL's host (a site's page calling its API host). The
  // daemon has checked it.
  host_origin?: string;
  // render orders the page's window in, two points wide in a screen corner,
  // for page scripts (a bot check) that do not run in a hidden window.
  render?: boolean;
  // stored_header, with host_page, is a header whose value the page keeps in
  // IndexedDB: read and sent in the page, never relayed back.
  stored_header?: StoredHeader;
};
export type StoredHeader = {
  header: string;
  database: string;
  store: string;
  key: string;
  field: string;
  expires_field?: string;
  wait_ms?: number;
};
type BrowserFetchResponse = {
  status: number;
  body?: string;
  error?: string;
  // Where the request ended up, when that is not where it was sent.
  redirected_to?: string;
};

// COOKIE_PREFIX names the result cookies a build that relayed results through
// the jar left behind. A partition can still hold some, so platform-login.ts
// captureCookies() skips the prefix and they never end up in the stored login
// jar.
export const COOKIE_PREFIX = "__vlbf_";

const LOGIN_WINDOW = { width: 480, height: 760 };
// Bound the whole operation: page load + webmssdk init + fetch + relay.
const DEFAULT_TIMEOUT_MS = 25000;
// The least time left for the result once the page is ready.
const MIN_RESULT_WAIT_MS = 150;
// Where the reused view parks between requests: no JS, no media, no network.
const BLANK_URL = "about:blank";
// Share of a request's budget that may be spent waiting for a free view; the
// rest funds the page load and relay.
const ACQUIRE_BUDGET = 0.4;
// A rendered page's window is ordered in, so its scripts run as they would for
// a person: WebKit pauses a page in a window that is hidden, off every screen
// or under the menu bar. It is RENDER_SIZE points wide, in the primary
// display's work area, and built there: a hidden window's resize does not land
// before it is shown.
const RENDER_SIZE = 2;
// How long a page is given to store a stored_header's record by default.
const STORED_HEADER_WAIT_MS = 15000;
// Header names a request may not set itself: the browser's own.
const BROWSER_HEADERS = new Set(["cookie", "user-agent", "host", "origin", "referer"]);
// Backstop for armIdle: a view's own navigation commits in ~160ms, but a commit
// event that never arrives must not wedge the context forever.
const IDLE_FALLBACK_MS = 3000;
// How long a caller that wants the whole page loaded waits for that once the
// document is ready.
const LOAD_GRACE_MS = 5000;
// How long a parked view is kept for the next request before its window, and the
// WebKit process holding the last page's memory, is closed.
const IDLE_CLOSE_MS = 60_000;

function partitionFor(platform: string): string {
  return `persist:${platform}`;
}

function eventUrl(e: unknown): string {
  const detail = (e as { data?: { detail?: unknown } })?.data?.detail;
  return typeof detail === "string" ? detail : "";
}

// pageURLFor returns a real platform page (with the signing JS) to host the
// fetch. Using the target URL's own origin keeps same-origin API calls (e.g.
// TikTok's api-live/user/room on www.tiktok.com) truly same-origin.
// A host_origin is used only with a host_page, and only when the target's host
// is its host or a subdomain of it; the daemon checked this too.
export function pageURLFor(targetURL: string, hostPage?: string, hostOrigin?: string): string {
  const target = new URL(targetURL);
  let origin = target.origin;
  if (hostPage && hostOrigin) {
    const host = new URL(hostOrigin);
    if (
      host.protocol === "https:" &&
      (target.host === host.host || target.host.endsWith("." + host.host))
    ) {
      origin = host.origin;
    }
  }
  return hostPage ? new URL(hostPage, origin + "/").href : origin + "/";
}

// fetchInit is the fetch options for a request's own headers. The browser sets
// the User-Agent and cookies itself, and takes the Referer as an option.
// A request to another origin than the page's carries no cookies, which a
// cross-origin API need not accept.
export function fetchInit(
  method: string,
  body: string,
  headers: Record<string, string> | undefined,
  crossOrigin = false,
): Record<string, unknown> {
  const init: Record<string, unknown> = {
    credentials: crossOrigin ? "same-origin" : "include",
    method: method || "GET",
  };
  if (body) init.body = body;
  const own: Record<string, string> = {};
  for (const [k, v] of Object.entries(headers ?? {})) {
    const name = k.toLowerCase();
    if (name === "referer") init.referrer = v;
    else if (name !== "user-agent" && name !== "cookie") own[k] = v;
  }
  if (Object.keys(own).length > 0) init.headers = own;
  return init;
}

// RESULT_KEY tags a host-message as a browser-context result; its value is the
// request's id.
const RESULT_KEY = "vlFetch";

// READY_KEY tags a host-message as a page's report that its document is ready.
const READY_KEY = "vlReady";

// REPORT_READY, part of the view's preload, posts that report once the page's
// document is parsed and its own scripts have run. Electrobun's dom-ready is no
// such signal: it is the page's load event, which waits for every video on the
// page to have a picture, and a hidden page's never get one (TikTok's feed).
export const REPORT_READY = `(function () {
  if (window !== window.top || window.__vlReady) return; window.__vlReady = true;
  document.addEventListener("DOMContentLoaded", function () {
    var bridge = window.__electrobunEventBridge ||
      (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.eventBridge);
    if (!bridge) return;
    bridge.postMessage(JSON.stringify({ id: "webviewEvent", type: "message", payload: {
      id: window.__electrobunWebviewId, eventName: "host-message",
      detail: JSON.stringify({ ${READY_KEY}: location.href }) } }));
  });
})();`;

// readyFromMessage reads a host-message event's detail as a page's report that
// its document is ready. The blank page a view parks on is not one.
export function readyFromMessage(detail: unknown): boolean {
  if (!detail || typeof detail !== "object") return false;
  const url = (detail as Record<string, unknown>)[READY_KEY];
  return typeof url === "string" && url.startsWith("http");
}

// What a loading page reports: its document is ready to run script, and then,
// if ever, that everything on it has loaded.
export type PageSignal = "ready" | "loaded";

// awaitPage returns what to hand a navigation's signals to. It calls done, once,
// when the page is ready to run script. With loaded, it waits for all of the page
// to load, but only graceMs longer than that. Without, a loaded says nothing: it
// can be the previous page's, whose request was answered before it came.
export function awaitPage(
  loaded: boolean,
  done: () => void,
  graceMs = LOAD_GRACE_MS,
): (signal: PageSignal) => void {
  let grace: ReturnType<typeof setTimeout> | undefined;
  let over = false;
  const finish = (): void => {
    if (over) return;
    over = true;
    clearTimeout(grace);
    done();
  };
  return (signal) => {
    if (!loaded) {
      if (signal === "ready") finish();
    } else if (signal === "loaded") finish();
    else grace ??= setTimeout(finish, graceMs);
  };
}

// buildInjectedScript returns main-world JS that waits for the platform's signing
// SDK to initialise, performs the fetch (so the SDK signs it), and posts the
// response back as a host-message event (see resultFromMessage). Runs entirely
// in-page.
export function buildInjectedScript(
  id: string,
  target: string,
  method: string,
  body: string,
  extractorRegex: string,
  bare = false,
  headers?: Record<string, string>,
  crossOrigin = false,
  storedHeader?: StoredHeader,
): string {
  const targetJSON = JSON.stringify(target);
  const initJSON = JSON.stringify(fetchInit(method, body, headers, crossOrigin));
  const stored =
    storedHeader && !BROWSER_HEADERS.has(storedHeader.header.toLowerCase()) ? storedHeader : null;
  const storedJSON = JSON.stringify(stored);
  const storedWait = stored?.wait_ms && stored.wait_ms > 0 ? stored.wait_ms : STORED_HEADER_WAIT_MS;
  const regexJSON = JSON.stringify(extractorRegex || "");
  const idJSON = JSON.stringify(id);
  return `(async () => {
  // The bridge is looked up now, before anything awaits, so the page's own
  // scripts have less chance to swap it.
  var BRIDGE = window.__electrobunEventBridge ||
    (window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.eventBridge);
  var VIEW = window.__electrobunWebviewId;
  function send(obj) {
    var detail = {};
    detail[${JSON.stringify(RESULT_KEY)}] = ${idJSON};
    detail.res = obj;
    BRIDGE.postMessage(JSON.stringify({ id: "webviewEvent", type: "message", payload: {
      id: VIEW, eventName: "host-message", detail: JSON.stringify(detail) } }));
  }
  function store(obj) {
    if (!BRIDGE) return; // nothing to answer over; bun times the request out
    try { send(obj); }
    catch (e) { try { send({ status: 0, error: "result relay failed: " + String(e) }); } catch (e2) {} }
  }
  try {
    // Wait (≤6s) for the signing SDK (webmssdk) to patch fetch. Checks the
    // patch itself (a native fetch reports [native code]) rather than only a
    // global the SDK happens to set, which could be renamed.
    function fetchPatched() {
      try { return String(window.fetch).indexOf("[native code]") === -1; }
      catch (e) { return false; }
    }
    var waited = 0;
    for (var i = 0; i < ${bare ? 0 : 60}; i++) {
      if (window.byted_acrawler && fetchPatched()) break;
      await new Promise(function (r) { setTimeout(r, 100); });
      waited += 100;
    }
    var ready = !!(window.byted_acrawler && fetchPatched());

    var opts = ${initJSON};

    // A header whose value the page keeps in IndexedDB: wait for the page's
    // own scripts to store a usable record, then send it. Opening the database
    // never creates it, so the page's own first open still sets it up.
    var SH = ${storedJSON};
    if (SH) {
      function readStored() {
        return new Promise(function (resolve) {
          var r;
          try { r = indexedDB.open(SH.database); } catch (e) { resolve(null); return; }
          r.onupgradeneeded = function () { try { r.transaction.abort(); } catch (e) {} };
          r.onerror = function () { resolve(null); };
          r.onsuccess = function () {
            var db = r.result;
            try {
              var g = db.transaction(SH.store).objectStore(SH.store).get(SH.key);
              g.onsuccess = function () { db.close(); resolve(g.result || null); };
              g.onerror = function () { db.close(); resolve(null); };
            } catch (e) { db.close(); resolve(null); }
          };
        });
      }
      var value = "";
      var until = Date.now() + ${storedWait};
      while (Date.now() < until) {
        var rec = await readStored();
        var v = rec && rec[SH.field];
        var fresh = !SH.expires_field || (rec && typeof rec[SH.expires_field] === "number" &&
          rec[SH.expires_field] > Date.now());
        if (typeof v === "string" && v && fresh) { value = v; break; }
        await new Promise(function (r) { setTimeout(r, 250); });
      }
      if (!value) {
        store({ status: 0, error: "page stored no " + SH.header + " within " + ${storedWait} + "ms" });
        return;
      }
      opts.headers = Object.assign({}, opts.headers || {});
      opts.headers[SH.header] = value;
    }

    // The SDK's wrapper can transiently return undefined instead of a Response
    // even after the wait above, so retry once and report it plainly.
    var resp = await fetch(${targetJSON}, opts);
    if (!resp || typeof resp.text !== "function") {
      await new Promise(function (r) { setTimeout(r, 500); });
      resp = await fetch(${targetJSON}, opts);
    }
    if (!resp || typeof resp.text !== "function") {
      store({
        status: 0,
        error: "signing fetch returned no response (sdk_ready=" + ready +
               ", waited_ms=" + waited + ")",
      });
      return;
    }
    var text = await resp.text();
    // Trim to just the requested block IN-PAGE so a big HTML page doesn't get
    // chunked whole through the cookie relay. The cloud supplies the pattern.
    var out = text;
    var RX = ${regexJSON};
    if (RX) {
      try {
        var m = text.match(new RegExp(RX));
        out = !m ? "" : m.length > 2
          ? m.slice(1).map(function (g) { return g == null ? "" : g; }).join("\\n")
          : (m[1] != null ? m[1] : m[0]);
      } catch (e) { out = ""; }
    }
    store({ status: resp.status, body: out, redirected_to: resp.redirected ? resp.url : "" });
  } catch (e) {
    store({ status: 0, error: String(e) });
  }
})();`;
}

// resultFromMessage reads a host-message event's detail as the result of
// request id: null when it is not one (another request's, or anything else the
// page sends). Only the fields of a response are taken, each of its own type.
export function resultFromMessage(detail: unknown, id: string): BrowserFetchResponse | null {
  if (!detail || typeof detail !== "object") return null;
  const d = detail as Record<string, unknown>;
  if (d[RESULT_KEY] !== id) return null;
  const res = d.res;
  if (!res || typeof res !== "object") return { status: 0, error: "malformed result" };
  const r = res as Record<string, unknown>;
  const out: BrowserFetchResponse = {
    status: typeof r.status === "number" && Number.isFinite(r.status) ? r.status : 0,
  };
  if (typeof r.body === "string") out.body = r.body;
  if (typeof r.error === "string") out.error = r.error;
  if (typeof r.redirected_to === "string" && r.redirected_to) out.redirected_to = r.redirected_to;
  return out;
}

// platformPartition is the platform's webview partition: its login's, where it
// has one, or one of its own that only these requests use.
async function platformPartition(session: DaemonSession, platform: string): Promise<string> {
  const platforms = await session.request<PlatformInfo[]>(Subjects.platforms);
  if (!platforms.some((p) => p.name === platform)) throw new Error(`unknown platform "${platform}"`);
  return partitionFor(platform);
}

// FetchContext is one long-lived hidden window + view, leased by one request at
// a time. onPage takes the current navigation's signals (see awaitPage); it is
// null once that navigation is over, and while the view sits parked on
// about:blank. onResult is the waiting request's: its id, and what to
// call with the result its injected script posts back.
type FetchContext = {
  win: BrowserWindow;
  view: BrowserView;
  onPage: ((signal: PageSignal) => void) | null;
  // idle resolves once the navigation the view started on its own has committed,
  // so navigate() never issues a loadURL that load would overtake. See armIdle.
  idle: Promise<void>;
  markIdle: () => void;
  onResult: { id: string; fire: (res: BrowserFetchResponse) => void } | null;
};

// armIdle re-arms ctx.idle ahead of a navigation the view starts on its own: the
// constructor's initial load, or park()'s. Until that commits, any loadURL we
// issue is silently overtaken by it, so navigate() awaits this first.
function armIdle(ctx: FetchContext): void {
  ctx.idle = new Promise<void>((resolve) => {
    const timer = setTimeout(resolve, IDLE_FALLBACK_MS);
    ctx.markIdle = () => {
      clearTimeout(timer);
      resolve();
    };
  });
}

// One login partition: its single hidden window + view, and any requests waiting
// their turn on it. A view hosts one page at a time, so requests are serialised
// here: subscribeBrowserFetch hands each request over as it arrives, and a
// request waits its turn only for its share of its own timeout (ACQUIRE_BUDGET),
// so one the daemon has given up on is never started.
type Partition = {
  ctx: FetchContext | null;
  busy: boolean;
  waiters: ((ctx: FetchContext) => void)[];
  // rendered is set once a rendered request has come for the partition: its
  // window is then built at renderFrame().
  rendered: boolean;
  // closeTimer closes the parked view once no request has leased it for
  // IDLE_CLOSE_MS.
  closeTimer: ReturnType<typeof setTimeout> | null;
};

const partitions = new Map<string, Partition>();

function partitionState(partition: string): Partition {
  let p = partitions.get(partition);
  if (!p) {
    p = { ctx: null, busy: false, waiters: [], rendered: false, closeTimer: null };
    partitions.set(partition, p);
  }
  return p;
}

type Frame = { x: number; y: number; width: number; height: number };

// fetchWindowOptions builds a fetch window hidden and inactive. Electrobun
// otherwise shows and activates a new window, and on Windows a shown window
// takes the foreground (out of a fullscreen game, too). The window is rebuilt
// after every idle close, so it must never appear.
export function fetchWindowOptions(frame: Frame, platform: NodeJS.Platform = process.platform) {
  return {
    title: "…",
    frame,
    url: BLANK_URL,
    sandbox: true,
    preload: MUTE_MEDIA + REPORT_READY,
    hidden: true,
    activate: false,
    // Borderless: AppKit moves a titled window when it is shown, and only a
    // titled one can join a tab group.
    styleMask: { Borderless: true, Titled: false, Closable: false, Miniaturizable: false, Resizable: false },
    // Windows and Linux read this instead of styleMask. On Windows a title bar
    // leaves a window of renderFrame()'s size no room for a page, and one with
    // none gets no webview.
    titleBarStyle: platform === "darwin" ? ("default" as const) : ("hidden" as const),
  };
}

// createContext builds one hidden window + view, parked on about:blank. Event
// handlers are attached exactly once, here — electrobun's `on()` has no `off()`,
// so per-request handlers would accumulate in the global emitter forever.
function createContext(partition: string, state: Partition): FetchContext {
  const refused = refusedByProxy();
  if (refused) throw new Error(refused);
  const frame = state.rendered
    ? renderFrame()
    : { x: 0, y: 0, width: LOGIN_WINDOW.width, height: LOGIN_WINDOW.height };
  // The page is the window's OWN webview: a BrowserView added on top of one
  // is never painted on Windows (see partitioned-window.ts). This view is
  // hidden either way, but there is no reason to keep the broken shape.
  const { win, view } = createPartitionedWindow(fetchWindowOptions(frame), partition);
  // Before a rendered request first shows it.
  keepOffTaskbar(win);
  // Platform pages autoplay with sound; nobody is watching this one.
  muteWebview(view);

  const ctx: FetchContext = {
    win,
    view,
    onPage: null,
    idle: Promise.resolve(),
    markIdle: () => {},
    onResult: null,
  };
  // The constructor above already queued a load; nothing may navigate until it
  // lands.
  armIdle(ctx);

  // A navigation event means the view's own pending load has landed, so a
  // loadURL of ours can no longer be overtaken by it.
  const onNavigation = (): void => ctx.markIdle();
  // Electrobun's dom-ready: the page's load event. The parking navigations have
  // one too; only a real platform page's counts.
  const onLoad = (e: unknown): void => {
    if (eventUrl(e).startsWith("http")) ctx.onPage?.("loaded");
  };
  // What the page posts over the event bridge: that its document is ready
  // (REPORT_READY), and the injected script's result. Anything else it sends, or
  // a result that arrives after its request gave up, matches neither and is
  // dropped.
  const onHostMessage = (e: unknown): void => {
    const detail = (e as { data?: { detail?: unknown } })?.data?.detail;
    if (readyFromMessage(detail)) {
      ctx.onPage?.("ready");
      return;
    }
    const waiting = ctx.onResult;
    if (!waiting) return;
    const res = resultFromMessage(detail, waiting.id);
    if (!res) return;
    ctx.onResult = null;
    waiting.fire(res);
  };
  view.on("did-navigate", onNavigation);
  view.on("did-commit-navigation", onNavigation);
  view.on("dom-ready", onLoad);
  (view.on as (name: string, handler: (e: unknown) => void) => void)("host-message", onHostMessage);
  // Should the window ever go away, drop the context so the next request
  // builds a replacement instead of driving a dead view.
  win.on("close", () => {
    if (state.ctx === ctx) state.ctx = null;
  });

  state.ctx = ctx;
  return ctx;
}

// acquire leases the partition's view, building it on first use. While a request
// holds it the next one waits, bounded by timeoutMs — the daemon abandons the
// request at its own NATS timeout, so an unbounded wait would leave us doing
// work for a reply nobody reads.
function acquire(partition: string, timeoutMs: number): Promise<FetchContext | null> {
  const state = partitionState(partition);
  cancelIdleClose(state);
  // Drop a view that died under us so this lease builds a replacement.
  if (state.ctx?.view.isRemoved) state.ctx = null;

  if (!state.busy) {
    state.busy = true;
    try {
      return Promise.resolve(state.ctx ?? createContext(partition, state));
    } catch (err) {
      // Never hold the lease for a view that failed to build: busy would stay
      // true forever and every later request (and refresh) would time out
      // waiting on a context that does not exist.
      state.busy = false;
      throw err;
    }
  }
  return new Promise<FetchContext | null>((resolve) => {
    const waiter = (ctx: FetchContext): void => {
      clearTimeout(timer);
      resolve(ctx);
    };
    const timer = setTimeout(() => {
      state.waiters = state.waiters.filter((w) => w !== waiter);
      resolve(null);
    }, timeoutMs);
    state.waiters.push(waiter);
  });
}

// release hands the view to the next waiter, or parks it until the next request.
function release(partition: string, ctx: FetchContext): void {
  const state = partitionState(partition);
  if (ctx.view.isRemoved && state.ctx === ctx) state.ctx = null;

  const next = state.waiters.shift();
  if (next) {
    // The lease passes straight on (stays busy). A live view is handed over
    // WITHOUT parking: the waiter navigates in the same tick, and a parking load
    // racing that navigation could blank the page out from under it.
    let handoff: FetchContext | null = null;
    try {
      handoff = state.ctx ?? createContext(partition, state);
    } catch (err) {
      console.error("[browser-context] failed to rebuild view for waiter", err);
    }
    if (handoff) {
      next(handoff);
      return;
    }
    // Nothing to hand over. Fall through and free the lease rather than hold it
    // for a waiter that can only time out.
  }
  if (state.ctx === ctx) park(ctx);
  state.busy = false;
  scheduleIdleClose(state);
}

function cancelIdleClose(state: Partition): void {
  if (state.closeTimer) clearTimeout(state.closeTimer);
  state.closeTimer = null;
}

// scheduleIdleClose closes the partition's parked window after IDLE_CLOSE_MS
// without a lease; the next request builds a fresh one. The partition is
// persistent, so its cookies survive the close.
function scheduleIdleClose(state: Partition): void {
  cancelIdleClose(state);
  state.closeTimer = setTimeout(() => {
    state.closeTimer = null;
    const ctx = state.ctx;
    if (!ctx || state.busy) return;
    state.ctx = null;
    try {
      ctx.win.close();
    } catch {
      /* already gone */
    }
  }, IDLE_CLOSE_MS);
}

// closeBrowserContexts closes every partition's window at once. A request
// using one fails, and the next builds a new window.
export function closeBrowserContexts(): void {
  for (const state of partitions.values()) {
    cancelIdleClose(state);
    const ctx = state.ctx;
    state.ctx = null;
    if (!ctx) continue;
    ctx.onResult?.fire({ status: 0, error: "the browser window was closed" });
    ctx.onResult = null;
    try {
      ctx.win.close();
    } catch {
      /* already gone */
    }
  }
}

// navigate drives the reused view to url and resolves once that page's document
// is ready to run script, or, with loaded, once the page has loaded (awaitPage).
async function navigate(ctx: FetchContext, url: string, timeoutMs: number, loaded = false): Promise<void> {
  // Let the view's own pending load land first, or it would overtake ours.
  await ctx.idle;
  return new Promise<void>((resolve, reject) => {
    // Ends this navigation's wait, leaving a later one's alone.
    const over = (): void => {
      clearTimeout(timer);
      if (ctx.onPage === onPage) ctx.onPage = null;
    };
    const timer = setTimeout(() => {
      over();
      reject(new Error("page load timed out"));
    }, timeoutMs);
    const onPage = awaitPage(loaded, () => {
      over();
      resolve();
    });
    ctx.onPage = onPage;
    ctx.view.loadURL(url);
  });
}

// park returns the view to about:blank so no platform page is left running JS,
// polling the network, or decoding video between requests.
function park(ctx: FetchContext): void {
  ctx.onPage = null;
  ctx.onResult = null;
  // Parking is a navigation of the view's own: the next request must wait it out
  // rather than race it (see armIdle).
  armIdle(ctx);
  try {
    ctx.view.loadURL(BLANK_URL);
  } catch {
    ctx.markIdle(); // nothing in flight to wait for
  }
}

// awaitResult waits for the injected script's result for id to be posted back,
// or for the deadline. It is armed before the script is injected, so a result
// can never arrive with nobody listening for it.
function awaitResult(ctx: FetchContext, id: string, timeoutMs: number): Promise<BrowserFetchResponse> {
  return new Promise<BrowserFetchResponse>((resolve) => {
    const timer = setTimeout(() => {
      if (ctx.onResult?.id === id) ctx.onResult = null;
      resolve({ status: 0, error: "browser fetch timed out" });
    }, timeoutMs);
    ctx.onResult = {
      id,
      fire: (res) => {
        clearTimeout(timer);
        resolve(res);
      },
    };
  });
}

// performFetch runs one request on a leased context. The caller holds the lease
// for the whole duration and releases (and parks) it afterwards.
async function performFetch(
  ctx: FetchContext,
  req: BrowserFetchRequest,
  timeoutMs: number,
): Promise<BrowserFetchResponse> {
  const pageURL = pageURLFor(req.url, req.host_page, req.host_origin);
  const crossOrigin = new URL(pageURL).origin !== new URL(req.url).origin;
  const id = Math.random().toString(36).slice(2) + Date.now().toString(36);
  const deadline = Date.now() + timeoutMs;
  console.log(
    `[browser-context] request platform=${req.platform} host=${new URL(req.url).host} page=${pageURL}`,
  );

  if (req.render) showRendered(ctx.win);
  try {
    return await fetchOnPage(ctx, req, pageURL, crossOrigin, id, deadline);
  } finally {
    if (req.render) hideWindow(ctx.win);
  }
}

// renderFrame is where a rendered page's window sits.
function renderFrame(): { x: number; y: number; width: number; height: number } {
  let area = { x: 0, y: 0, width: RENDER_SIZE, height: RENDER_SIZE };
  try {
    const wa = Screen.getPrimaryDisplay().workArea;
    if (wa.width > RENDER_SIZE && wa.height > RENDER_SIZE) area = wa;
  } catch {
    /* no display info: the origin corner still works */
  }
  return {
    x: area.x + area.width - RENDER_SIZE,
    y: area.y + area.height - RENDER_SIZE,
    width: RENDER_SIZE,
    height: RENDER_SIZE,
  };
}

// showRendered orders a context's window in, without taking focus.
function showRendered(win: BrowserWindow): void {
  try {
    win.showInactive();
  } catch (err) {
    console.error("[browser-context] could not order the window in", err);
  }
}

function hideWindow(win: BrowserWindow): void {
  try {
    win.hide();
  } catch {
    /* the window is gone; release() drops the context */
  }
}

// fetchOnPage loads the host page and runs the request on it.
async function fetchOnPage(
  ctx: FetchContext,
  req: BrowserFetchRequest,
  pageURL: string,
  crossOrigin: boolean,
  id: string,
  deadline: number,
): Promise<BrowserFetchResponse> {
  try {
    // The whole budget covers page load + webmssdk init + fetch + relay, so the
    // load gets the full remaining time and whatever is left funds the relay.
    // A host_page may have work of its own to finish first (earning a pass), so
    // it is given until it has loaded.
    await navigate(ctx, pageURL, deadline - Date.now(), Boolean(req.host_page));
  } catch (err) {
    return { status: 0, error: String(err) };
  }

  console.log(`[browser-context] page ready; injecting fetch (id=${id})`);
  // The document is ready; webmssdk loads shortly after. Listen for the result,
  // then inject the fetch (it waits for the SDK internally).
  const result = awaitResult(ctx, id, Math.max(deadline - Date.now(), MIN_RESULT_WAIT_MS));
  ctx.view.executeJavascript(
    buildInjectedScript(
      id,
      req.url,
      req.method || "GET",
      req.body || "",
      req.extractor_regex || "",
      Boolean(req.host_page),
      req.headers,
      crossOrigin,
      req.host_page ? req.stored_header : undefined,
    ),
  );
  return await result;
}

// runBrowserFetch executes one request inside the partition's hidden platform
// webview and returns the platform's response (or an error the daemon relays as
// a failed check, leaving the stream restricted).
async function runBrowserFetch(
  session: DaemonSession,
  req: BrowserFetchRequest,
): Promise<BrowserFetchResponse> {
  if (!req?.url || !req?.platform) return { status: 0, error: "invalid request" };
  const refused = refusedByProxy();
  if (refused) return { status: 0, error: refused };

  let partition: string;
  try {
    partition = await platformPartition(session, req.platform);
  } catch (err) {
    return { status: 0, error: String(err) };
  }

  // One budget covers waiting for a view AND the fetch itself — the daemon
  // abandons us at its own timeout, so the two must share, not stack. Waiting is
  // capped at a fraction of it so a lease that arrives late still has time to be
  // worth something.
  const timeoutMs = req.timeout_ms && req.timeout_ms > 0 ? req.timeout_ms : DEFAULT_TIMEOUT_MS;
  const deadline = Date.now() + timeoutMs;

  if (req.render) {
    const state = partitionState(partition);
    if (!state.rendered) {
      state.rendered = true;
      // A window built for hidden use is rebuilt at the render frame once free.
      if (state.ctx && !state.busy) {
        state.ctx.win.close();
        state.ctx = null;
      }
    }
  }

  let ctx: FetchContext | null;
  try {
    ctx = await acquire(partition, Math.floor(timeoutMs * ACQUIRE_BUDGET));
  } catch (err) {
    return { status: 0, error: "browser context unavailable: " + String(err) };
  }
  if (!ctx) return { status: 0, error: "browser context busy" };

  let res: BrowserFetchResponse;
  try {
    res = await performFetch(ctx, req, deadline - Date.now());
  } catch (err) {
    res = { status: 0, error: String(err) };
  } finally {
    release(partition, ctx);
  }
  console.log(
    `[browser-context] finish status=${res.status} bodyLen=${res.body?.length ?? 0}` +
      (res.error ? ` error=${res.error}` : ""),
  );
  return res;
}

// LoginView is the slice of a leased context another module may drive. It
// exposes navigation and fire-and-forget script only: the lease owner parks the
// view afterwards, and nothing outside this file should touch the BrowserView's
// lifecycle.
export type LoginView = {
  // navigate drives the view to url, resolving once the page has loaded, or
  // shortly after its document is ready if the rest never does.
  navigate: (url: string, timeoutMs: number) => Promise<void>;
  // run executes js in the loaded page, without a result.
  run: (js: string) => void;
};

// withLoginView leases the platform's pooled hidden webview, runs fn on it, and
// parks it afterwards, so the background login refresh (platform-login.ts)
// shares the view the signed fetches above use rather than creating a native
// window + view of its own each time.
//
// Returns null when the view could not be leased within acquireMs, i.e. a
// signed fetch holds it, which loads a platform page in this partition anyway.
export async function withLoginView<T>(
  platform: string,
  acquireMs: number,
  fn: (view: LoginView) => Promise<T>,
): Promise<T | null> {
  const partition = partitionFor(platform);
  const ctx = await acquire(partition, acquireMs);
  if (!ctx) return null;
  try {
    return await fn({
      navigate: (url, timeoutMs) => navigate(ctx, url, timeoutMs, true),
      run: (js) => ctx.view.executeJavascript(js),
    });
  } finally {
    release(partition, ctx);
  }
}

// SITE_DATA names each kind of web data to clear from a partition. The SDK's
// "all" clears none of them: the native side matches only these names.
export const SITE_DATA: Parameters<
  ReturnType<typeof Session.fromPartition>["clearStorageData"]
>[0] = ["cookies", "localStorage", "sessionStorage", "indexedDB", "cache"];

// How long withPartitionCookies waits for a view busy with a signed fetch.
const PARTITION_ACQUIRE_MS = 5000;

// withPartitionCookies runs fn where the partition's cookie jar can be written.
// The cookie API reaches a partition fully only through one of its live
// webviews (on macOS a remove without one does nothing), so fn runs while the
// partition's hidden view is leased and its first load has landed. A view busy
// with a signed fetch is live too, so fn still runs if the lease times out.
export async function withPartitionCookies<T>(partition: string, fn: () => T): Promise<T> {
  const ctx = await acquire(partition, PARTITION_ACQUIRE_MS);
  if (!ctx) return fn();
  try {
    await ctx.idle;
    return fn();
  } finally {
    release(partition, ctx);
  }
}

// subscribeBrowserFetch wires the LOCAL NATS request-reply handler. Call on every
// connect (subscriptions live on the current connection), like startLoginRefresh.
export function subscribeBrowserFetch(session: DaemonSession): () => void {
  // Concurrent: requests queue in acquire(), where each waits only for a share
  // of its own budget. Queued one by one on the subscription instead, a run of
  // timeouts keeps later requests waiting past the daemon's own timeout, and
  // each then runs in full for nobody (#227).
  const unsubscribe = session.subscribeRequest<BrowserFetchRequest, BrowserFetchResponse>(
    PLATFORM_BROWSERFETCH_SUBJECT,
    (reqMsg) => runBrowserFetch(session, reqMsg),
    { concurrent: true },
  );
  // Announce only after the handler is wired, so a check released by this can
  // never arrive before there is something to serve it. The daemon sets those
  // checks aside rather than retrying them, so without this they wait for the
  // streamer's next ordinary poll.
  session.publish(PLATFORM_BROWSERFETCH_READY_SUBJECT);
  return unsubscribe;
}
