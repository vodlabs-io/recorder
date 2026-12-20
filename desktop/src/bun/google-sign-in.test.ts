import { afterAll, beforeAll, beforeEach, describe, expect, test } from "bun:test";
import { Session } from "electrobun/main";
import {
  forgetGoogleSignIn,
  getGoogleSignIn,
  GOOGLE_PARTITION,
  isGoogleCookieDomain,
  lendGoogleSignIn,
  moveGoogleCookies,
  recoverGoogleSignIn,
  returnGoogleSignIn,
  setGoogleSignInShared,
  setStateStoreForTests,
  sharesGoogleSignIn,
} from "./google-sign-in";

type FakeCookie = {
  name: string;
  value: string;
  domain: string;
  path?: string;
  httpOnly?: boolean;
  secure?: boolean;
  sameSite?: string;
  expirationDate?: number;
};

// Partition → jar. The fake removes like the macOS wrapper: the first cookie of
// that name whose domain matches the URL's host.
const jars = new Map<string, FakeCookie[]>();
// Partitions whose cookie writes fail.
const failingSets = new Set<string>();
const jar = (p: string): FakeCookie[] => jars.get(p) ?? [];

const fakeSession = (partition: string) => ({
  cookies: {
    get: () => jar(partition).map((c) => ({ ...c })),
    set: (cookie: FakeCookie) => {
      if (failingSets.has(partition)) return false;
      const same = (c: FakeCookie) =>
        c.name === cookie.name && c.domain === cookie.domain && (c.path ?? "/") === (cookie.path ?? "/");
      jars.set(partition, [...jar(partition).filter((c) => !same(c)), { ...cookie }]);
      return true;
    },
    remove: (url: string, name: string) => {
      const host = new URL(url).hostname;
      const list = jar(partition);
      const i = list.findIndex(
        (c) =>
          c.name === name &&
          (c.domain.startsWith(".")
            ? host.endsWith(c.domain) || host === c.domain.slice(1)
            : host === c.domain),
      );
      if (i < 0) return false;
      jars.set(partition, list.filter((_, j) => j !== i));
      return true;
    },
    clear: () => jars.set(partition, []),
  },
  clearStorageData: () => {},
});

type State = { shared: boolean; held: boolean; lent?: { platform: string; partition: string } };
let saved: State;
function useState(initial: State): void {
  saved = initial;
  setStateStoreForTests({
    load: async () => structuredClone(saved),
    save: async (s) => {
      saved = structuredClone(s);
    },
  });
}

// A signed-in Google account, as a Google sign-in leaves it.
const googleSignIn = (tag: string): FakeCookie[] => [
  { name: "SID", value: `sid-${tag}`, domain: ".google.com", expirationDate: 2e9 },
  { name: "__Secure-1PSID", value: `psid-${tag}`, domain: ".google.com", httpOnly: true, secure: true, expirationDate: 2e9 },
  { name: "__Host-GAPS", value: `gaps-${tag}`, domain: "accounts.google.com", httpOnly: true, secure: true, expirationDate: 2e9 },
  { name: "SID", value: `ytsid-${tag}`, domain: ".youtube.com", expirationDate: 2e9 },
];
const values = (p: string) => jar(p).map((c) => c.value).sort();

const TIKTOK = "persist:tiktok";
const tiktokLogin = { url: "https://www.tiktok.com/login", cookie_domains: ["tiktok.com"] };
const tiktokSession: FakeCookie = { name: "sessionid", value: "tt", domain: ".tiktok.com" };

let previousFromPartition: unknown;
beforeAll(() => {
  previousFromPartition = (Session as { fromPartition?: unknown }).fromPartition;
  Object.assign(Session, { fromPartition: fakeSession });
});
afterAll(() => {
  Object.assign(Session, { fromPartition: previousFromPartition });
  useState({ shared: false, held: false });
});
beforeEach(() => {
  jars.clear();
  failingSets.clear();
});

describe("isGoogleCookieDomain", () => {
  test("matches Google's sign-in domains, country ones and YouTube", () => {
    for (const d of [".google.com", "google.com", "accounts.google.com", ".google.co.uk", "www.google.de", ".google.com.br", ".youtube.com"]) {
      expect(isGoogleCookieDomain(d)).toBe(true);
    }
  });

  test("rejects lookalikes and other sites", () => {
    for (const d of ["notgoogle.com", "google.com.evil.net", "googleapis.com", ".tiktok.com", "", undefined]) {
      expect(isGoogleCookieDomain(d)).toBe(false);
    }
  });
});

describe("sharesGoogleSignIn", () => {
  test("a login made of Google cookies keeps its own", () => {
    expect(sharesGoogleSignIn({ url: "https://accounts.google.com/", cookie_domains: ["youtube.com"] })).toBe(false);
    expect(sharesGoogleSignIn(tiktokLogin)).toBe(true);
    expect(sharesGoogleSignIn({ url: "https://example.com/" })).toBe(true);
  });
});

describe("moveGoogleCookies", () => {
  test("moves only Google cookies, with their attributes, and replaces the destination's", () => {
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    jars.set(TIKTOK, [tiktokSession, { name: "SID", value: "old", domain: ".google.com" }]);

    expect(moveGoogleCookies(GOOGLE_PARTITION, TIKTOK)).toEqual({ count: 4, signedIn: true });

    expect(jar(GOOGLE_PARTITION)).toEqual([]);
    expect(values(TIKTOK)).toEqual(["gaps-kept", "psid-kept", "sid-kept", "tt", "ytsid-kept"]);
    const psid = jar(TIKTOK).find((c) => c.name === "__Secure-1PSID");
    expect(psid).toMatchObject({ httpOnly: true, secure: true, expirationDate: 2e9 });
  });

  test("a failed write leaves the cookies where they were", () => {
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    jars.set(TIKTOK, [tiktokSession]);
    failingSets.add(TIKTOK);

    expect(moveGoogleCookies(GOOGLE_PARTITION, TIKTOK)).toBeNull();

    expect(values(GOOGLE_PARTITION)).toEqual(["gaps-kept", "psid-kept", "sid-kept", "ytsid-kept"]);
    expect(jar(TIKTOK)).toEqual([tiktokSession]);
  });
});

describe("lending the Google sign-in", () => {
  test("with sharing off, nothing moves", async () => {
    useState({ shared: false, held: false });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    jars.set(TIKTOK, [tiktokSession]);

    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);

    expect(jar(TIKTOK)).toEqual([tiktokSession]);
    expect(saved.lent).toBeUndefined();
  });

  test("lends it to the sign-in window and takes it back when the window closes", async () => {
    useState({ shared: true, held: true });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    jars.set(TIKTOK, [tiktokSession]);

    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);
    expect(jar(GOOGLE_PARTITION)).toEqual([]);
    expect(values(TIKTOK)).toContain("psid-kept");
    expect(saved.lent).toEqual({ platform: "tiktok", partition: TIKTOK });

    await returnGoogleSignIn("tiktok");
    expect(values(GOOGLE_PARTITION)).toEqual(["gaps-kept", "psid-kept", "sid-kept", "ytsid-kept"]);
    expect(jar(TIKTOK)).toEqual([tiktokSession]);
    expect(saved).toEqual({ shared: true, held: true });
    expect(await getGoogleSignIn()).toEqual({ supported: true, shared: true, held: true });
  });

  test("keeps the first Google sign-in made in a sign-in window", async () => {
    useState({ shared: true, held: false });
    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);
    // The user continues with Google in the window.
    jars.set(TIKTOK, [tiktokSession, ...googleSignIn("new")]);

    await returnGoogleSignIn("tiktok");

    expect(values(GOOGLE_PARTITION)).toEqual(["gaps-new", "psid-new", "sid-new", "ytsid-new"]);
    expect(jar(TIKTOK)).toEqual([tiktokSession]);
    expect(saved.held).toBe(true);
  });

  test("a window opened while another has it keeps its own", async () => {
    useState({ shared: true, held: true });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    const twitch = "persist:twitch";
    jars.set(twitch, googleSignIn("twitch-own"));

    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);
    await lendGoogleSignIn("twitch", { url: "https://www.twitch.tv/login", cookie_domains: ["twitch.tv"] }, twitch);
    await returnGoogleSignIn("twitch");

    expect(values(twitch)).toContain("psid-twitch-own");
    expect(values(TIKTOK)).toContain("psid-kept");

    await returnGoogleSignIn("tiktok");
    expect(values(GOOGLE_PARTITION)).toContain("psid-kept");
  });

  test("YouTube keeps its own Google sign-in", async () => {
    useState({ shared: true, held: true });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    const youtube = "persist:youtube";
    jars.set(youtube, googleSignIn("yt-own"));

    await lendGoogleSignIn("youtube", { url: "https://accounts.google.com/", cookie_domains: ["youtube.com"] }, youtube);
    await returnGoogleSignIn("youtube");

    expect(values(youtube)).toContain("psid-yt-own");
    expect(values(GOOGLE_PARTITION)).toContain("psid-kept");
  });

  test("a failed lend leaves the window out, keeping its own sign-in", async () => {
    useState({ shared: true, held: true });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    failingSets.add(TIKTOK);

    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);
    expect(saved.lent).toBeUndefined();
    failingSets.clear();
    jars.set(TIKTOK, googleSignIn("made-in-window"));
    await returnGoogleSignIn("tiktok");

    expect(values(GOOGLE_PARTITION)).toContain("psid-kept");
    expect(values(TIKTOK)).toContain("psid-made-in-window");
  });
});

describe("after a quit with the sign-in lent out", () => {
  test("launch takes it back", async () => {
    useState({ shared: true, held: true, lent: { platform: "tiktok", partition: TIKTOK } });
    jars.set(TIKTOK, [tiktokSession, ...googleSignIn("kept")]);

    await recoverGoogleSignIn();

    expect(values(GOOGLE_PARTITION)).toContain("psid-kept");
    expect(jar(TIKTOK)).toEqual([tiktokSession]);
    expect(saved.lent).toBeUndefined();
  });

  test("a lend cut short keeps the whole sign-in and drops the partial copy", async () => {
    useState({ shared: true, held: true, lent: { platform: "tiktok", partition: TIKTOK } });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    jars.set(TIKTOK, [tiktokSession, googleSignIn("kept")[0]]);

    await recoverGoogleSignIn();

    expect(values(GOOGLE_PARTITION)).toEqual(["gaps-kept", "psid-kept", "sid-kept", "ytsid-kept"]);
    expect(jar(TIKTOK)).toEqual([tiktokSession]);
    expect(saved.lent).toBeUndefined();
  });

  test("the next sign-in window takes it back before borrowing", async () => {
    useState({ shared: true, held: true, lent: { platform: "twitch", partition: "persist:twitch" } });
    jars.set("persist:twitch", googleSignIn("kept"));

    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);

    expect(jar("persist:twitch")).toEqual([]);
    expect(values(TIKTOK)).toContain("psid-kept");
    expect(saved.lent).toEqual({ platform: "tiktok", partition: TIKTOK });
    await returnGoogleSignIn("tiktok");
  });
});

describe("forgetting the Google sign-in", () => {
  test("turning sharing off deletes the kept sign-in", async () => {
    useState({ shared: true, held: true });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));

    expect(await setGoogleSignInShared(false)).toEqual({ supported: true, shared: false, held: false });
    expect(jar(GOOGLE_PARTITION)).toEqual([]);
  });

  test("Sign out of Google also deletes a lent sign-in, and sharing stays on", async () => {
    useState({ shared: true, held: true });
    jars.set(GOOGLE_PARTITION, googleSignIn("kept"));
    jars.set(TIKTOK, [tiktokSession]);
    await lendGoogleSignIn("tiktok", tiktokLogin, TIKTOK);

    expect(await forgetGoogleSignIn()).toEqual({ supported: true, shared: true, held: false });
    expect(jar(TIKTOK)).toEqual([tiktokSession]);

    // The window closing afterwards brings nothing back.
    await returnGoogleSignIn("tiktok");
    expect(jar(GOOGLE_PARTITION)).toEqual([]);
  });
});
