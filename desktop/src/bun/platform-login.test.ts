import { afterEach, beforeEach, describe, expect, jest, mock, spyOn, test } from "bun:test";
import { Session } from "electrobun/main";
import { DaemonError } from "../../../shared/daemon/connection";
import type { DaemonSession } from "../../../shared/daemon/session";
import { Subjects } from "../../../shared/daemon/subjects";
import { closeBrowserContexts, COOKIE_PREFIX } from "./browser-context";
import {
  hostAllowed,
  keepSessionCookies,
  refreshPlatformLogin,
  runPlatformLogin,
  signOutPlatform,
  storageCookieScript,
} from "./platform-login";

// hostAllowed is the capture-side half of the cookie guard: it decides which of
// a login partition's cookies are stored at all. It matters most where a
// sign-in spans two registrable domains, because the stored jar is later
// replayed WHOLE to every host the descriptor allows.
describe("hostAllowed", () => {
  test("keeps the platform's own domain and its subdomains", () => {
    const d = ["tiktok.com"];
    for (const host of [".tiktok.com", "tiktok.com", "www.tiktok.com", "WEBCAST.TikTok.com"]) {
      expect(hostAllowed(d, host)).toBe(true);
    }
  });

  test("rejects lookalikes and unrelated hosts", () => {
    const d = ["tiktok.com"];
    for (const host of ["eviltiktok.com", "tiktok.com.evil.com", "example.com"]) {
      expect(hostAllowed(d, host)).toBe(false);
    }
  });

  test("keeps youtube.com cookies but not the Google ones signed in alongside them", () => {
    const d = ["youtube.com"];
    expect(hostAllowed(d, ".youtube.com")).toBe(true);
    expect(hostAllowed(d, "www.youtube.com")).toBe(true);
    // The YouTube sign-in runs on accounts.google.com and leaves its own
    // cookies in the same partition. They authenticate the whole Google
    // account and must never be stored as, or sent as, a YouTube login.
    expect(hostAllowed(d, ".google.com")).toBe(false);
    expect(hostAllowed(d, "accounts.google.com")).toBe(false);
  });

  test("keeps bigo.tv cookies but not the Facebook or Google ones it signs in through", () => {
    const d = ["bigo.tv"];
    // ta.bigo.tv answers the room lookup the login is spent on.
    expect(hostAllowed(d, ".bigo.tv")).toBe(true);
    expect(hostAllowed(d, "ta.bigo.tv")).toBe(true);
    // BIGO's sign-in page offers Facebook and Google alongside its own phone
    // and app flows, so those providers' cookies land in the same partition.
    // They authenticate the whole Facebook/Google account, not a BIGO session.
    expect(hostAllowed(d, ".facebook.com")).toBe(false);
    expect(hostAllowed(d, "accounts.google.com")).toBe(false);
    // The media CDN is authorized by the signed URL the lookup returns.
    expect(hostAllowed(d, "cubetecn.com")).toBe(false);
    expect(hostAllowed(d, "bigovideo.tv")).toBe(false);
  });

  test("drops a cookie whose domain cannot be read", () => {
    // Unattributable: the jar is not per-host, so there is no way to know it
    // belongs to the platform rather than to the sign-in provider.
    expect(hostAllowed(["youtube.com"], undefined)).toBe(false);
    expect(hostAllowed(["youtube.com"], "")).toBe(false);
  });

  test("enforces nothing when the descriptor declares no domains", () => {
    expect(hostAllowed(undefined, "anything.example")).toBe(true);
    expect(hostAllowed([], "anything.example")).toBe(true);
  });
});

// storageCookieScript copies a local-storage value (Fansly's session token)
// into a first-party cookie, so the native capture stores it with the jar.
describe("storageCookieScript", () => {
  test("is empty without entries, and skips unsafe cookie names", () => {
    expect(storageCookieScript(undefined)).toBe("");
    expect(storageCookieScript([])).toBe("");
    expect(storageCookieScript([{ key: "k", cookie: "bad name;" }])).toBe("");
  });

  test("names the key, field and cookie it copies", () => {
    const js = storageCookieScript([
      { key: "session_active_session", field: "token", cookie: "vl_session_token" },
    ]);
    expect(js).toContain('"key":"session_active_session"');
    expect(js).toContain('"field":"token"');
    expect(js).toContain('"cookie":"vl_session_token"');
    // It must parse as a script the page can run.
    expect(() => new Function(js)).not.toThrow();
  });
});

// fakeDaemon answers the two requests a refresh makes before it opens a page:
// the stored logins, and the daemon's current platform list.
function fakeDaemon(
  stored: string[],
  platforms: () => Promise<unknown>,
): DaemonSession {
  return {
    request: async (subject: string) => {
      if (subject === Subjects.platformLoginList) {
        return stored.map((platform) => ({ platform, captured_at: 1 }));
      }
      if (subject === Subjects.platforms) return platforms();
      throw new Error(`unexpected request ${subject}`);
    },
  } as unknown as DaemonSession;
}

// A stored login can outlive its platform's place in the daemon's list (the
// list follows the service). The refresh sweep must pass over it quietly: as an
// error it went to the error reports on every sweep (Sentry RECORDER-N).
describe("refreshPlatformLogin without a login descriptor", () => {
  afterEach(() => {
    (console.error as unknown as { mockRestore?: () => void }).mockRestore?.();
    (console.warn as unknown as { mockRestore?: () => void }).mockRestore?.();
  });

  test("skips a stored login the platform list offers no login for, warning once", async () => {
    const errors = spyOn(console, "error").mockImplementation(() => {});
    const warns = spyOn(console, "warn").mockImplementation(() => {});
    const session = fakeDaemon(["instagram"], async () => [
      { name: "instagram", display_name: "Instagram" },
      { name: "twitch", display_name: "Twitch", login: { url: "https://www.twitch.tv/login" } },
    ]);

    expect(await refreshPlatformLogin(session, "instagram")).toBe("skipped");
    expect(await refreshPlatformLogin(session, "instagram")).toBe("skipped");

    expect(errors).not.toHaveBeenCalled();
    expect(warns).toHaveBeenCalledTimes(1);
  });

  test("skips a stored login whose platform the list no longer names", async () => {
    const errors = spyOn(console, "error").mockImplementation(() => {});
    spyOn(console, "warn").mockImplementation(() => {});
    const session = fakeDaemon(["oldplatform"], async () => [{ name: "twitch" }]);

    expect(await refreshPlatformLogin(session, "oldplatform")).toBe("skipped");
    expect(errors).not.toHaveBeenCalled();
  });

  test("still reports a platform list the daemon could not send", async () => {
    const errors = spyOn(console, "error").mockImplementation(() => {});
    const session = fakeDaemon(["youtube"], async () => {
      throw new Error("timeout");
    });

    expect(await refreshPlatformLogin(session, "youtube")).toBe("failed");
    expect(errors).toHaveBeenCalledTimes(1);
  });
});

// The sign-in window, faked: a test plays the platform's page by filling the
// login partition's cookie jar and firing navigations.
type FakeCookie = {
  name: string;
  value: string;
  domain: string;
  expirationDate?: number;
  httpOnly?: boolean;
};
type FakeWindow = { closed: boolean; navigate(url: string): void };

const jars = new Map<string, FakeCookie[]>();
// The sign-in windows opened, and how many live webviews each partition has,
// the app's hidden ones included.
const windows: FakeWindow[] = [];
const liveViews = new Map<string, number>();
// The partitions holding a session in local storage.
const localStorages = new Set<string>();
const twitchJar = (): FakeCookie[] => jars.get("persist:twitch") ?? [];
const twitchCookie = (name: string, value: string): FakeCookie => ({
  name,
  value,
  domain: ".twitch.tv",
});

Object.assign(Session, {
  fromPartition: (partition: string) => ({
    cookies: {
      get: () => jars.get(partition) ?? [],
      // Like the native side: clearing and removing reach a partition only
      // through one of its live webviews, and say nothing when there is none.
      clear: () => {
        if (liveViews.get(partition)) jars.set(partition, []);
      },
      remove: (_url: string, name: string) => {
        if (!liveViews.get(partition)) return;
        jars.set(partition, (jars.get(partition) ?? []).filter((c) => c.name !== name));
      },
      set: (cookie: FakeCookie) => {
        const jar = jars.get(partition) ?? [];
        const same = (c: FakeCookie) => c.name === cookie.name && c.domain === cookie.domain;
        // Like WebKit: a copy without HttpOnly is accepted, but the HttpOnly
        // cookie it would replace stays.
        if (jar.some((c) => same(c) && c.httpOnly) && !cookie.httpOnly) return true;
        jars.set(partition, [...jar.filter((c) => !same(c)), cookie]);
        return true;
      },
    },
    // The native side matches these names one by one: "all" is none of them.
    clearStorageData: (types: string[] | "all") => {
      if (!liveViews.get(partition) || types === "all") return;
      if (types.includes("cookies")) jars.set(partition, []);
      if (types.includes("localStorage")) localStorages.delete(partition);
    },
  }),
});

mock.module("./partitioned-window", () => ({
  createPartitionedWindow: (opts: { hidden?: boolean }, partition: string) => {
    const handlers = new Map<string, ((e: unknown) => void)[]>();
    const on = (event: string, handler: (e: unknown) => void) =>
      handlers.set(event, [...(handlers.get(event) ?? []), handler]);
    const fire = (event: string, e: unknown) =>
      (handlers.get(event) ?? []).forEach((handler) => handler(e));
    const w: FakeWindow = {
      closed: false,
      navigate: (url) => {
        fire("did-navigate", { data: { detail: url } });
        fire("dom-ready", { data: { detail: url } });
      },
    };
    if (!opts.hidden) windows.push(w);
    liveViews.set(partition, (liveViews.get(partition) ?? 0) + 1);
    const close = () => {
      if (w.closed) return;
      w.closed = true;
      liveViews.set(partition, (liveViews.get(partition) ?? 0) - 1);
    };
    const loadURL = (url: string) => queueMicrotask(() => w.navigate(url));
    loadURL("about:blank");
    return {
      win: { on, close },
      view: { on, executeJavascript: () => {}, remove: () => {}, loadURL },
    };
  },
}));
mock.module("./login-popups", () => ({ enableLoginPopups: () => {} }));

// signInDaemon answers what a sign-in asks the daemon, and keeps the logins it
// is asked to store. stored is the login it holds for Twitch, if any.
function signInDaemon(stored: { healthy: boolean } | null) {
  const sets: unknown[] = [];
  const session = {
    request: async (subject: string, payload?: unknown) => {
      if (subject === Subjects.platforms) {
        return [
          {
            name: "twitch",
            login: {
              url: "https://www.twitch.tv/login",
              cookie_domains: ["twitch.tv"],
              session_cookie: "auth-token",
            },
          },
        ];
      }
      if (subject === Subjects.platformLoginList) {
        return stored ? [{ platform: "twitch", captured_at: 1, healthy: stored.healthy }] : [];
      }
      if (subject === Subjects.platformLoginSet) {
        sets.push(payload);
        return {};
      }
      if (subject === Subjects.platformLoginRemove) return {};
      throw new Error(`unexpected request ${subject}`);
    },
  } as unknown as DaemonSession;
  return { session, sets };
}

// advance moves the fake clock, then lets the promises it woke run.
async function advance(ms: number): Promise<void> {
  jest.advanceTimersByTime(ms);
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

describe("runPlatformLogin", () => {
  beforeEach(() => {
    jest.useFakeTimers();
    closeBrowserContexts();
    liveViews.clear();
    jars.clear();
    windows.length = 0;
  });
  afterEach(() => {
    jest.useRealTimers();
  });

  test("Sign in again opens a login page when the window holds the turned-away session", async () => {
    jars.set("persist:twitch", [twitchCookie("auth-token", "old"), twitchCookie("unique_id", "d")]);
    const { session, sets } = signInDaemon({ healthy: false });

    const done = runPlatformLogin(session, "twitch");
    await advance(0);
    expect(twitchJar()).toEqual([]);

    // Nothing is captured until the user signs in.
    await advance(5000);
    expect(sets).toEqual([]);

    jars.set("persist:twitch", [twitchCookie("auth-token", "new")]);
    windows[0].navigate("https://www.twitch.tv/");
    await advance(3000);

    expect(await done).toBe(true);
    expect(sets).toEqual([
      {
        platform: "twitch",
        cookies: [expect.objectContaining({ name: "auth-token", value: "new" })],
        sign_in: true,
      },
    ]);
  });

  test("a fresh sign-in opens a login page however good the stored login looks", async () => {
    jars.set("persist:twitch", [twitchCookie("auth-token", "old"), twitchCookie("unique_id", "d")]);
    const { session, sets } = signInDaemon({ healthy: true });

    const done = runPlatformLogin(session, "twitch", true);
    await advance(5000);
    expect(twitchJar()).toEqual([]);
    expect(sets).toEqual([]);

    jars.set("persist:twitch", [twitchCookie("auth-token", "new")]);
    windows[0].navigate("https://www.twitch.tv/");
    await advance(3000);

    expect(await done).toBe(true);
    expect(sets).toHaveLength(1);
  });

  test("says why, and opens no window, while the stored logins are locked", async () => {
    jars.set("persist:twitch", [twitchCookie("auth-token", "kept")]);
    const { session } = signInDaemon({ healthy: true });
    const request = session.request.bind(session);
    session.request = (async (subject: string, payload?: unknown) => {
      if (subject === Subjects.platformLoginList) {
        throw new DaemonError("logins_locked", "stored platform logins are locked");
      }
      return request(subject, payload);
    }) as typeof session.request;

    await expect(runPlatformLogin(session, "twitch")).rejects.toThrow("logins are locked");
    expect(windows).toEqual([]);
    expect(twitchJar()).toHaveLength(1);
  });

  test("a page that signs out while the capture settles stores nothing", async () => {
    jars.set("persist:twitch", [twitchCookie("auth-token", "old")]);
    const { session, sets } = signInDaemon({ healthy: true });

    const done = runPlatformLogin(session, "twitch");
    await advance(0);
    windows[0].navigate("https://www.twitch.tv/");
    // The platform rejects the session as its page loads, and signs out.
    jars.set("persist:twitch", []);
    await advance(3000);
    expect(sets).toEqual([]);
    expect(windows[0].closed).toBe(false);

    // The user signs in: the next poll sees it, and the capture settles.
    jars.set("persist:twitch", [twitchCookie("auth-token", "new")]);
    await advance(2000);
    await advance(3000);

    expect(await done).toBe(true);
    expect(sets).toEqual([
      expect.objectContaining({
        cookies: [expect.objectContaining({ name: "auth-token", value: "new" })],
        sign_in: true,
      }),
    ]);
  });
});

// The app closes a login's hidden webview when nothing uses it, so signing out
// has none open: the wipe opens one, or the next sign-in would be captured at
// once as the account just signed out of (GitHub #200, #258).
// What a refresh found is remembered per login and by time, so each test gets a
// login of its own, on a later day than the last.
let refreshLogins = 0;

// refreshDaemon answers what a background refresh asks the daemon about its
// Twitch login, and keeps what the refresh tells it.
function refreshDaemon(login: { pasted?: boolean } = {}) {
  const state = { healthy: true, last_checked_at: 0, captured_at: ++refreshLogins * 1000 };
  const told: string[] = [];
  const session = {
    request: async (subject: string, payload?: unknown) => {
      if (subject === Subjects.platforms) {
        return [
          {
            name: "twitch",
            login: {
              url: "https://www.twitch.tv/login",
              cookie_domains: ["twitch.tv"],
              session_cookie: "auth-token",
            },
          },
        ];
      }
      if (subject === Subjects.platformLoginList) {
        return [{ platform: "twitch", ...state, ...login }];
      }
      if (subject === Subjects.platformLoginSet) {
        told.push("stored");
        state.captured_at++;
        return {};
      }
      if (subject === Subjects.platformLoginHealth) {
        state.healthy = (payload as { healthy: boolean }).healthy;
        state.last_checked_at = Math.floor(Date.now() / 1000);
        told.push(state.healthy ? "healthy" : "expired");
        return true;
      }
      throw new Error(`unexpected request ${subject}`);
    },
  } as unknown as DaemonSession;
  return { session, state, told };
}

describe("refreshPlatformLogin", () => {
  const signedIn = () => [twitchCookie("auth-token", "t"), twitchCookie("unique_id", "u")];
  const signedOut = () => [twitchCookie("unique_id", "u")];
  // What Date.now() reads. Only sweep moves it.
  let now = 0;

  // sweep runs one background refresh, sweepMs after the one before it.
  async function sweep(session: DaemonSession, sweepMs = 10 * 60 * 1000): Promise<string> {
    now += sweepMs;
    const done = refreshPlatformLogin(session, "twitch");
    for (let i = 0; i < 12; i++) await advance(1000);
    return done;
  }

  beforeEach(() => {
    jest.useFakeTimers();
    closeBrowserContexts();
    liveViews.clear();
    jars.clear();
    windows.length = 0;
    now = Date.UTC(2027, 0, 1 + refreshLogins);
    spyOn(Date, "now").mockImplementation(() => now);
    spyOn(console, "warn").mockImplementation(() => {});
  });
  afterEach(() => {
    (console.warn as unknown as { mockRestore?: () => void }).mockRestore?.();
    (Date.now as unknown as { mockRestore?: () => void }).mockRestore?.();
    jest.useRealTimers();
  });

  test("a cookie read that comes back empty says nothing about the login", async () => {
    const { session, told } = refreshDaemon();

    for (let i = 0; i < 4; i++) expect(await sweep(session)).toBe("failed");
    expect(told).toEqual([]);

    jars.set("persist:twitch", signedIn());
    expect(await sweep(session)).toBe("refreshed");
    expect(told).toEqual(["stored"]);
  });

  test("one refresh without the session cookie doesn't expire the login", async () => {
    const { session, told } = refreshDaemon();

    jars.set("persist:twitch", signedOut());
    expect(await sweep(session)).toBe("unconfirmed");
    jars.set("persist:twitch", signedIn());
    expect(await sweep(session)).toBe("refreshed");
    jars.set("persist:twitch", signedOut());
    expect(await sweep(session)).toBe("unconfirmed");

    expect(told).toEqual(["stored"]);
  });

  test("a second refresh in a row without it does, and the page is then left alone", async () => {
    const { session, told } = refreshDaemon();
    jars.set("persist:twitch", signedOut());

    expect(await sweep(session)).toBe("unconfirmed");
    expect(await sweep(session)).toBe("logged_out");
    expect(await sweep(session)).toBe("skipped");

    expect(told).toEqual(["expired"]);
  });

  test("a new sign-in starts the count again", async () => {
    const { session, state, told } = refreshDaemon();
    jars.set("persist:twitch", signedOut());

    expect(await sweep(session)).toBe("unconfirmed");
    state.captured_at += 100;
    expect(await sweep(session)).toBe("unconfirmed");

    expect(told).toEqual([]);
  });

  test("an expired login recovers when its session is found again", async () => {
    const { session, state, told } = refreshDaemon();
    jars.set("persist:twitch", signedOut());
    await sweep(session);
    expect(await sweep(session)).toBe("logged_out");

    jars.set("persist:twitch", signedIn());
    expect(await sweep(session, 60 * 60 * 1000)).toBe("refreshed");

    expect(told).toEqual(["expired", "stored", "healthy"]);
    expect(state.healthy).toBe(true);
  });

  test("a login a signed-in check has turned away since stays expired", async () => {
    const { session, state, told } = refreshDaemon();
    jars.set("persist:twitch", signedOut());
    await sweep(session);
    expect(await sweep(session)).toBe("logged_out");
    state.last_checked_at = Math.floor(Date.now() / 1000) + 60;
    expect(await sweep(session, 60 * 60 * 1000)).toBe("logged_out");

    jars.set("persist:twitch", signedIn());
    expect(await sweep(session, 60 * 60 * 1000)).toBe("refreshed");

    expect(told).toEqual(["expired", "stored"]);
    expect(state.healthy).toBe(false);
  });

  test("leaves a pasted login alone, whatever the login window holds", async () => {
    const { session, told } = refreshDaemon({ pasted: true });

    jars.set("persist:twitch", signedOut());
    expect(await sweep(session)).toBe("skipped");
    // Another account's session, from a sign-in the paste replaced.
    jars.set("persist:twitch", signedIn());
    expect(await sweep(session)).toBe("skipped");

    expect(told).toEqual([]);
  });
});

describe("signOutPlatform", () => {
  beforeEach(() => {
    jest.useFakeTimers();
    closeBrowserContexts();
    liveViews.clear();
    jars.clear();
    windows.length = 0;
  });
  afterEach(() => {
    jest.useRealTimers();
  });

  test("clears the login's web data when no webview of its partition is open", async () => {
    jars.set("persist:twitch", [twitchCookie("auth-token", "old")]);
    localStorages.add("persist:twitch");
    const { session } = signInDaemon(null);
    expect(liveViews.get("persist:twitch") ?? 0).toBe(0);

    const done = signOutPlatform(session, "twitch");
    await advance(0);
    await advance(3000);
    await done;

    expect(twitchJar()).toEqual([]);
    expect(localStorages.has("persist:twitch")).toBe(false);
    expect(windows).toEqual([]);
  });

  test("the next sign-in waits for the user", async () => {
    jars.set("persist:twitch", [twitchCookie("auth-token", "old")]);
    const { session, sets } = signInDaemon(null);
    const signedOut = signOutPlatform(session, "twitch");
    await advance(3000);
    await signedOut;

    const done = runPlatformLogin(session, "twitch");
    await advance(3000);
    windows[0].navigate("https://www.twitch.tv/login");
    await advance(5000);
    expect(sets).toEqual([]);

    jars.set("persist:twitch", [twitchCookie("auth-token", "other-account")]);
    windows[0].navigate("https://www.twitch.tv/");
    await advance(3000);
    expect(await done).toBe(true);
    expect(sets).toEqual([
      expect.objectContaining({
        cookies: [expect.objectContaining({ name: "auth-token", value: "other-account" })],
      }),
    ]);
  });
});

// keepSessionCookies dates a login's session-only cookies in its webview, so
// the webview still holds them after the app restarts. Without it a SOOP or
// CHZZK login, whose session cookie has no expiry, turned Expired at the first
// refresh after every launch.
describe("keepSessionCookies", () => {
  const soop = {
    url: "https://login.sooplive.com/",
    cookie_domains: ["sooplive.com"],
    session_cookie: "AuthTicket",
  };
  const now = Date.UTC(2026, 11, 16);
  const nowS = Math.floor(now / 1000);
  const soopJar = (): FakeCookie[] => jars.get("persist:soop") ?? [];
  const byName = (name: string) => soopJar().find((c) => c.name === name);

  beforeEach(() => jars.clear());

  test("dates the session-only cookies of a login whose session cookie has no expiry", () => {
    jars.set("persist:soop", [
      { name: "AuthTicket", value: "t", domain: ".sooplive.com" },
      { name: "UserTicket", value: "u", domain: ".sooplive.com" },
      { name: "_ga", value: "g", domain: ".sooplive.com", expirationDate: nowS + 100 },
      { name: "other", value: "o", domain: ".example.com" },
      { name: `${COOKIE_PREFIX}result`, value: "r", domain: ".sooplive.com" },
    ]);

    expect(keepSessionCookies(soop, "persist:soop", false, now)).toBe(2);

    expect(byName("AuthTicket")?.expirationDate).toBe(nowS + 30 * 24 * 60 * 60);
    expect(byName("UserTicket")?.expirationDate).toBe(nowS + 30 * 24 * 60 * 60);
    expect(byName("AuthTicket")?.value).toBe("t");
    // The platform's own expiry, other sites' cookies and the signed-fetch
    // relay's cookies stay as they are.
    expect(byName("_ga")?.expirationDate).toBe(nowS + 100);
    expect(byName("other")?.expirationDate).toBeUndefined();
    expect(byName(`${COOKIE_PREFIX}result`)?.expirationDate).toBeUndefined();
  });

  test("dates an HttpOnly session cookie and keeps it HttpOnly", () => {
    const warn = spyOn(console, "warn").mockImplementation(() => {});
    try {
      jars.set("persist:soop", [
        { name: "AuthTicket", value: "t", domain: ".sooplive.com", httpOnly: true },
      ]);

      expect(keepSessionCookies(soop, "persist:soop", false, now)).toBe(1);

      expect(byName("AuthTicket")?.expirationDate).toBe(nowS + 30 * 24 * 60 * 60);
      expect(byName("AuthTicket")?.httpOnly).toBe(true);
      expect(warn).not.toHaveBeenCalled();
    } finally {
      warn.mockRestore();
    }
  });

  test("warns when the webview keeps the session cookie undated", () => {
    const warn = spyOn(console, "warn").mockImplementation(() => {});
    const fromPartition = Session.fromPartition;
    // A cookie API that drops HttpOnly on write: the store keeps the original.
    const dropsHttpOnly = spyOn(Session, "fromPartition").mockImplementation((partition) => {
      const s = fromPartition(partition);
      const set = (c: FakeCookie) => s.cookies.set({ ...c, httpOnly: false });
      return { ...s, cookies: { ...s.cookies, set } } as unknown as ReturnType<
        typeof Session.fromPartition
      >;
    });
    try {
      jars.set("persist:soop", [
        { name: "AuthTicket", value: "t", domain: ".sooplive.com", httpOnly: true },
      ]);

      keepSessionCookies(soop, "persist:soop", false, now);

      expect(byName("AuthTicket")?.expirationDate).toBeUndefined();
      expect(warn).toHaveBeenCalledWith(
        "platform login: the session cookie was not kept (persist:soop)",
      );
    } finally {
      dropsHttpOnly.mockRestore();
      warn.mockRestore();
    }
  });

  test("leaves a login whose session cookie the platform dated alone", () => {
    jars.set("persist:soop", [
      { name: "AuthTicket", value: "t", domain: ".sooplive.com", expirationDate: nowS + 100 },
      { name: "UserTicket", value: "u", domain: ".sooplive.com" },
    ]);

    expect(keepSessionCookies(soop, "persist:soop", false, now)).toBe(0);
    expect(byName("UserTicket")?.expirationDate).toBeUndefined();
  });

  test("dates again a session-only login's cookies, and the ones the platform replaced since", () => {
    const given = nowS + 100;
    jars.set("persist:soop", [
      { name: "AuthTicket", value: "t", domain: ".sooplive.com", expirationDate: given },
      { name: "RDB", value: "r", domain: ".sooplive.com", expirationDate: given },
      { name: "UserTicket", value: "new", domain: ".sooplive.com" },
      { name: "_ga", value: "g", domain: ".sooplive.com", expirationDate: nowS + 200 },
    ]);

    expect(keepSessionCookies(soop, "persist:soop", true, now)).toBe(3);

    for (const name of ["AuthTicket", "RDB", "UserTicket"]) {
      expect(byName(name)?.expirationDate).toBe(nowS + 30 * 24 * 60 * 60);
    }
    // The platform's own date stays.
    expect(byName("_ga")?.expirationDate).toBe(nowS + 200);
  });

  test("does nothing when the partition is signed out, or the login names no session cookie", () => {
    jars.set("persist:soop", [{ name: "UserTicket", value: "u", domain: ".sooplive.com" }]);
    expect(keepSessionCookies(soop, "persist:soop", false, now)).toBe(0);
    expect(keepSessionCookies({ ...soop, session_cookie: "" }, "persist:soop", false, now)).toBe(0);
    expect(byName("UserTicket")?.expirationDate).toBeUndefined();
  });

  test("a sign-in stores the jar undated, then dates it in the window", async () => {
    jest.useFakeTimers();
    try {
      windows.length = 0;
      const sets: unknown[] = [];
      const session = {
        request: async (subject: string, payload?: unknown) => {
          if (subject === Subjects.platforms) return [{ name: "soop", login: soop }];
          if (subject === Subjects.platformLoginList) return [];
          if (subject === Subjects.platformLoginSet) {
            sets.push(payload);
            return {};
          }
          throw new Error(`unexpected request ${subject}`);
        },
      } as unknown as DaemonSession;

      const done = runPlatformLogin(session, "soop");
      await advance(0);
      jars.set("persist:soop", [{ name: "AuthTicket", value: "t", domain: ".sooplive.com" }]);
      windows[0].navigate("https://www.sooplive.com/");
      await advance(3000);

      expect(await done).toBe(true);
      // What the daemon stores is the platform's cookie, undated.
      expect(sets).toEqual([
        expect.objectContaining({
          cookies: [expect.objectContaining({ name: "AuthTicket", expires: undefined })],
        }),
      ]);
      // What the webview keeps is dated, so it outlives the app.
      expect(typeof byName("AuthTicket")?.expirationDate).toBe("number");
    } finally {
      jest.useRealTimers();
    }
  });
});
