import { describe, expect, test } from "bun:test";
import {
  REPORT_READY,
  awaitPage,
  buildInjectedScript,
  fetchInit,
  fetchWindowOptions,
  pageURLFor,
  readyFromMessage,
  resultFromMessage,
} from "./browser-context";

// runInPage runs an injected script against a stand-in page: fetch answers with
// response, the event bridge records what is posted to it (when bridge is set),
// and the jar refuses every write, since results must not go through it.
async function runInPage(
  js: string,
  response: { status: number; text: string; redirected?: boolean; url?: string },
  bridge = true,
): Promise<{ posted: unknown[]; cookieWrites: number }> {
  const posted: unknown[] = [];
  let cookieWrites = 0;
  const window: Record<string, unknown> = { __electrobunWebviewId: 7 };
  if (bridge) window.__electrobunEventBridge = { postMessage: (m: string) => posted.push(JSON.parse(m)) };
  const fetch = async () => ({
    status: response.status,
    redirected: response.redirected ?? false,
    url: response.url ?? "",
    text: async () => response.text,
  });
  window.fetch = fetch;
  const document = {
    set cookie(_v: string) {
      cookieWrites++;
    },
  };
  await new Function("window", "fetch", "document", "return " + js)(window, fetch, document);
  return { posted, cookieWrites };
}

describe("pageURLFor", () => {
  test("defaults to the origin's front page", () => {
    expect(pageURLFor("https://www.tiktok.com/api/x?y=1")).toBe("https://www.tiktok.com/");
  });

  test("names a page of the request's own origin", () => {
    expect(pageURLFor("https://www.instagram.com/api/x", "/robots.txt")).toBe(
      "https://www.instagram.com/robots.txt",
    );
  });

  test("a host origin hosts the page for its own subdomain's requests", () => {
    expect(pageURLFor("https://api.rplay.live/live/x", "/p/streams", "https://rplay.live")).toBe(
      "https://rplay.live/p/streams",
    );
  });

  test("a host origin that is not a parent of the request's host is ignored", () => {
    for (const origin of ["https://other.live", "http://rplay.live", "https://api.rplay.live.evil.test"]) {
      expect(pageURLFor("https://api.rplay.live/x", "/p", origin)).toBe("https://api.rplay.live/p");
    }
    expect(pageURLFor("https://api.rplay.live/x", undefined, "https://rplay.live")).toBe(
      "https://api.rplay.live/",
    );
  });

  test("a host page can never leave the origin it is relative to by its path", () => {
    expect(new URL(pageURLFor("https://a.example/x", "robots.txt")).host).toBe("a.example");
  });
});

describe("fetchInit", () => {
  test("sends the request's own headers and leaves the browser's to the browser", () => {
    const init = fetchInit("GET", "", {
      "X-IG-App-ID": "1",
      Referer: "https://www.instagram.com/",
      "User-Agent": "ua",
      Cookie: "a=b",
    });
    expect(init).toEqual({
      credentials: "include",
      method: "GET",
      referrer: "https://www.instagram.com/",
      headers: { "X-IG-App-ID": "1" },
    });
  });

  test("a request to another origin than the page's sends no cookies", () => {
    expect(fetchInit("GET", "", undefined, true).credentials).toBe("same-origin");
  });

  test("a request with no headers sets none", () => {
    expect(fetchInit("POST", "body", undefined)).toEqual({
      credentials: "include",
      method: "POST",
      body: "body",
    });
  });
});

describe("buildInjectedScript", () => {
  test("waits for the signing SDK on a signed page only", () => {
    expect(buildInjectedScript("id", "https://a/x", "GET", "", "")).toContain("i < 60");
    expect(buildInjectedScript("id", "https://a/x", "GET", "", "", true)).toContain("i < 0");
  });

  test("reports where a redirect ended up", () => {
    expect(buildInjectedScript("id", "https://a/x", "GET", "", "")).toContain("redirected_to");
  });

  test("reads a stored header's value in the page and sends it", () => {
    const js = buildInjectedScript("id", "https://a/x", "GET", "", "", true, undefined, true, {
      header: "x-browser-pass",
      database: "db",
      store: "records",
      key: "pass",
      field: "pass",
      expires_field: "renewAt",
      wait_ms: 1000,
    });
    expect(js).toContain('"x-browser-pass"');
    expect(js).toContain("1000");
    expect(() => new Function(js)).not.toThrow();
  });

  test("never sets one of the browser's own headers from storage", () => {
    const js = buildInjectedScript("id", "https://a/x", "GET", "", "", true, undefined, false, {
      header: "Cookie",
      database: "db",
      store: "s",
      key: "k",
      field: "f",
    });
    expect(js).toContain("var SH = null;");
  });

  test("is script a JavaScript engine can parse", () => {
    const js = buildInjectedScript("id", "https://a/x", "GET", "", "(a)(b)", true, { "X-A": "1" });
    expect(() => new Function(js)).not.toThrow();
  });
});

describe("the injected script's result", () => {
  test("is posted back over the event bridge as a host-message, never the jar", async () => {
    const js = buildInjectedScript("req1", "https://a/x", "GET", "", "", true);
    const { posted, cookieWrites } = await runInPage(js, { status: 200, text: "hello" });
    expect(cookieWrites).toBe(0);
    expect(posted).toHaveLength(1);
    const msg = posted[0] as { id: string; type: string; payload: { id: number; eventName: string; detail: string } };
    expect(msg.id).toBe("webviewEvent");
    expect(msg.type).toBe("message");
    expect(msg.payload.id).toBe(7);
    expect(msg.payload.eventName).toBe("host-message");
    // Electrobun hands a host-message's detail to listeners JSON-parsed.
    expect(resultFromMessage(JSON.parse(msg.payload.detail), "req1")).toEqual({
      status: 200,
      body: "hello",
    });
  });

  test("carries a large page whole, in one message", async () => {
    const big = "x".repeat(200_000);
    const js = buildInjectedScript("req2", "https://a/x", "GET", "", "", true);
    const { posted } = await runInPage(js, { status: 200, text: big });
    const detail = JSON.parse((posted[0] as { payload: { detail: string } }).payload.detail);
    expect(resultFromMessage(detail, "req2")?.body).toBe(big);
  });

  test("reports a redirect and an extractor's match", async () => {
    const js = buildInjectedScript("req3", "https://a/x", "GET", "", "id=(\\d+)", true);
    const { posted } = await runInPage(js, {
      status: 200,
      text: "<p>id=42</p>",
      redirected: true,
      url: "https://a/login",
    });
    const detail = JSON.parse((posted[0] as { payload: { detail: string } }).payload.detail);
    expect(resultFromMessage(detail, "req3")).toEqual({
      status: 200,
      body: "42",
      redirected_to: "https://a/login",
    });
  });

  test("with no event bridge, the page posts nothing and does not throw", async () => {
    const js = buildInjectedScript("req4", "https://a/x", "GET", "", "", true);
    const { posted, cookieWrites } = await runInPage(js, { status: 200, text: "x" }, false);
    expect(posted).toHaveLength(0);
    expect(cookieWrites).toBe(0);
  });
});

describe("resultFromMessage", () => {
  test("takes only the result of the request it waits for", () => {
    const detail = { vlFetch: "a", res: { status: 404, body: "{}" } };
    expect(resultFromMessage(detail, "a")).toEqual({ status: 404, body: "{}" });
    expect(resultFromMessage(detail, "b")).toBeNull();
  });

  test("ignores anything else a page sends", () => {
    for (const d of [undefined, null, "text", 3, { vlSniff: 1, hit: {} }, { res: { status: 200 } }]) {
      expect(resultFromMessage(d, "a")).toBeNull();
    }
  });

  test("keeps only a response's own fields, each of its own type", () => {
    expect(
      resultFromMessage(
        { vlFetch: "a", res: { status: "200", body: 5, error: "boom", redirected_to: "", extra: "x" } },
        "a",
      ),
    ).toEqual({ status: 0, error: "boom" });
    expect(resultFromMessage({ vlFetch: "a", res: null }, "a")).toEqual({
      status: 0,
      error: "malformed result",
    });
  });
});

describe("a page's report that it is ready", () => {
  // loadPage runs the preload script in a stand-in page and returns what it
  // posted before and after the document was ready.
  function loadPage(href: string, { framed = false, times = 1 } = {}) {
    const posted: { payload: { id: number; eventName: string; detail: string } }[] = [];
    const listeners: (() => void)[] = [];
    const window: Record<string, unknown> = {
      __electrobunWebviewId: 7,
      __electrobunEventBridge: { postMessage: (m: string) => posted.push(JSON.parse(m)) },
    };
    window.top = framed ? {} : window;
    const document = {
      addEventListener: (name: string, fn: () => void) => {
        if (name === "DOMContentLoaded") listeners.push(fn);
      },
    };
    for (let i = 0; i < times; i++) {
      new Function("window", "document", "location", REPORT_READY)(window, document, { href });
    }
    const early = posted.length;
    for (const fn of listeners) fn();
    return { early, posted };
  }

  test("is posted once the document is ready, not when the page has loaded", () => {
    const { early, posted } = loadPage("https://www.tiktok.com/", { times: 2 });
    expect(early).toBe(0);
    expect(posted).toHaveLength(1);
    expect(posted[0].payload.id).toBe(7);
    expect(posted[0].payload.eventName).toBe("host-message");
    expect(readyFromMessage(JSON.parse(posted[0].payload.detail))).toBe(true);
  });

  test("comes from the page itself only, not from a frame in it", () => {
    expect(loadPage("https://ads.example/", { framed: true }).posted).toHaveLength(0);
  });

  test("is not taken from the blank page a view parks on, or from other messages", () => {
    const { posted } = loadPage("about:blank");
    expect(readyFromMessage(JSON.parse(posted[0].payload.detail))).toBe(false);
    for (const d of [undefined, null, "text", { vlFetch: "a", res: {} }, { vlReady: 1 }]) {
      expect(readyFromMessage(d)).toBe(false);
    }
  });

  test("is in the hidden window's preload", () => {
    const opts = fetchWindowOptions({ x: 0, y: 0, width: 1, height: 1 });
    expect(opts.preload).toContain(REPORT_READY);
    expect(() => new Function(opts.preload)).not.toThrow();
  });
});

describe("awaitPage", () => {
  const GRACE = 20;
  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

  test("a request starts once the document is ready, though the page never loads", () => {
    let done = 0;
    awaitPage(false, () => done++)("ready");
    expect(done).toBe(1);
  });

  test("the previous page's load event starts nothing", () => {
    let done = 0;
    const signal = awaitPage(false, () => done++);
    signal("loaded");
    expect(done).toBe(0);
    signal("ready");
    expect(done).toBe(1);
  });

  test("a caller that wants the page loaded waits for it", async () => {
    let done = 0;
    const signal = awaitPage(true, () => done++, GRACE);
    signal("ready");
    expect(done).toBe(0);
    signal("loaded");
    expect(done).toBe(1);
    await sleep(GRACE * 2);
    expect(done).toBe(1);
  });

  test("but not forever", async () => {
    let done = 0;
    awaitPage(true, () => done++, GRACE)("ready");
    await sleep(GRACE * 2);
    expect(done).toBe(1);
  });
});

describe("fetchWindowOptions", () => {
  test("builds the window hidden and without taking focus", () => {
    const frame = { x: 0, y: 0, width: 480, height: 760 };
    const opts = fetchWindowOptions(frame);
    expect(opts.hidden).toBe(true);
    expect(opts.activate).toBe(false);
    expect(opts.frame).toEqual(frame);
    expect(opts.url).toBe("about:blank");
    expect(opts.sandbox).toBe(true);
  });

  test("builds it without a title bar, by the option each platform reads", () => {
    const frame = { x: 0, y: 0, width: 2, height: 2 };
    for (const platform of ["win32", "linux"] as const) {
      expect(fetchWindowOptions(frame, platform).titleBarStyle).toBe("hidden");
    }
    const mac = fetchWindowOptions(frame, "darwin");
    expect(mac.styleMask).toMatchObject({ Borderless: true, Titled: false });
    expect(mac.titleBarStyle).toBe("default");
  });
});
