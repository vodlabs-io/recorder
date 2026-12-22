// Shared Google sign-in for the platform sign-in windows (desktop only).
//
// Every sign-in window has a storage partition of its own (platform-login.ts),
// so a Google sign-in made in one is not seen by the next. With sharing on (an
// Accounts setting, off by default), one Google sign-in is kept in a partition
// of its own and lent to the sign-in window that opens: its Google cookies move
// into the platform's partition before the window opens and move back once it
// closes. A Google sign-in made in that window comes back the same way, so the
// first one is kept for every later window.
//
// Moved, never copied: Google rotates its session cookies, so two live copies
// of one sign-in would soon stop working. One window borrows at a time; another
// window opened meanwhile keeps a Google sign-in of its own, as with sharing
// off. YouTube's login is a Google sign-in itself, so a platform whose login
// spans a Google domain never borrows (sharesGoogleSignIn).
//
// PRIVACY: the cookies only move between this app's own webview partitions on
// this device. A platform login never includes them (hostAllowed in
// platform-login.ts drops them), and they are never sent to the daemon.

import { Session, Updater, type Cookie } from "electrobun/main";
import { mkdirSync } from "fs";
import { join } from "path";
import type { GoogleSignInState, LoginFlow } from "../../../shared/types";
import { SITE_DATA, withPartitionCookies } from "./browser-context";

// The partition that keeps the Google sign-in between sign-in windows. No page
// is ever loaded in it.
export const GOOGLE_PARTITION = "persist:shared-google-sign-in";

// Hosts whose cookies make up a Google sign-in: Google's own domains (country
// ones too) and YouTube's, which a Google sign-in also signs in.
const GOOGLE_HOST =
  /(^|\.)(google\.(com|[a-z]{2}|co\.[a-z]{2}|com\.[a-z]{2})|youtube\.com)$/;

// Cookies whose presence means a Google account is signed in.
const SIGNED_IN_COOKIES = new Set(["SID", "__Secure-1PSID", "__Secure-3PSID"]);

// isGoogleCookieDomain reports whether a cookie domain belongs to Google's
// sign-in.
export function isGoogleCookieDomain(domain: string | undefined): boolean {
  if (!domain) return false;
  return GOOGLE_HOST.test(domain.replace(/^\./, "").toLowerCase());
}

// sharesGoogleSignIn reports whether a platform's sign-in window may borrow the
// shared Google sign-in: not when its own login is made of Google cookies.
export function sharesGoogleSignIn(login: LoginFlow): boolean {
  return !(login.cookie_domains ?? []).some((d) => isGoogleCookieDomain(d));
}

// State is what is kept across launches. lent holds the partition the Google
// sign-in was moved into until it comes back, so a borrow cut short by a quit
// or crash is returned at the next launch.
type State = {
  shared: boolean;
  // A signed-in Google account is kept, or lent out.
  held: boolean;
  lent?: { platform: string; partition: string };
};

export type StateStore = {
  load(): Promise<State>;
  save(state: State): Promise<void>;
};

const fileStore: StateStore = {
  async load() {
    try {
      const s = (await Bun.file(await stateFile()).json()) as Partial<State>;
      return { shared: s.shared === true, held: s.held === true, lent: s.lent };
    } catch {
      return { shared: false, held: false };
    }
  },
  async save(state) {
    try {
      await Bun.write(await stateFile(), JSON.stringify(state));
    } catch (err) {
      console.error("google sign-in: saving the setting failed", err);
    }
  },
};

async function stateFile(): Promise<string> {
  const dir = await Updater.appDataFolder();
  mkdirSync(dir, { recursive: true });
  return join(dir, "google-sign-in.json");
}

let store: StateStore = fileStore;
// The platform whose sign-in window has the Google sign-in right now.
let borrower: string | null = null;

// reach runs fn where a partition's cookie jar can be written.
type Reach = <T>(partition: string, fn: () => T) => Promise<T>;
let reach: Reach = withPartitionCookies;

// setStateStoreForTests swaps where the state is kept, and reaches cookie jars
// without a webview.
export function setStateStoreForTests(s: StateStore): void {
  store = s;
  reach = async (_partition, fn) => fn();
  borrower = null;
}

// Operations run one at a time: a window can close while the next one opens.
let queue: Promise<unknown> = Promise.resolve();
function serial<T>(fn: () => Promise<T>): Promise<T> {
  const run = queue.then(fn, fn);
  queue = run.catch(() => {});
  return run;
}

function googleCookies(partition: string): Cookie[] {
  return Session.fromPartition(partition)
    .cookies.get({})
    .filter((c) => isGoogleCookieDomain(c.domain));
}

// removeGoogleCookies deletes the partition's Google cookies. A removal by URL
// and name can take another cookie of the same name first, so it sweeps until
// none is left. Returns whether none is.
function removeGoogleCookies(partition: string): boolean {
  const s = Session.fromPartition(partition);
  for (let pass = 0; pass < 3; pass++) {
    const left = googleCookies(partition);
    if (left.length === 0) return true;
    for (const c of left) {
      const host = (c.domain ?? "").replace(/^\./, "");
      s.cookies.remove(`https://${host}${c.path ?? "/"}`, c.name);
    }
  }
  return googleCookies(partition).length === 0;
}

// Moved is what a move carried: how many cookies, and whether they hold a
// signed-in account.
type Moved = { count: number; signedIn: boolean };

// moveGoogleCookies moves every Google cookie from one partition to another,
// replacing the Google cookies the destination had. Returns null when the move
// failed; a failed move leaves the cookies where they were.
//
// PRIVACY: names and values are never logged.
export function moveGoogleCookies(from: string, to: string): Moved | null {
  const cookies = googleCookies(from);
  if (cookies.length === 0) return { count: 0, signedIn: false };
  if (!removeGoogleCookies(to)) return null;
  const dst = Session.fromPartition(to);
  for (const c of cookies) {
    if (dst.cookies.set(c) === false) {
      console.warn(`google sign-in: a cookie could not be moved (${from} → ${to})`);
      removeGoogleCookies(to);
      return null;
    }
  }
  if (!removeGoogleCookies(from)) {
    // Two live copies would sign each other out: keep only the original.
    console.warn(`google sign-in: the moved cookies could not be removed (${from})`);
    removeGoogleCookies(to);
    return null;
  }
  return {
    count: cookies.length,
    signedIn: cookies.some(
      (c) => SIGNED_IN_COOKIES.has(c.name) && /(^|\.)google\.com$/i.test(c.domain ?? ""),
    ),
  };
}

function moveBetween(from: string, to: string): Promise<Moved | null> {
  return reach(from, () =>
    reach(to, () => moveGoogleCookies(from, to)),
  );
}

// takeBack returns a lent Google sign-in to GOOGLE_PARTITION. The caller holds
// the queue.
async function takeBack(state: State): Promise<State> {
  const lent = state.lent;
  if (!lent) return state;
  let next: State;
  const kept = await reach(GOOGLE_PARTITION, () => googleCookies(GOOGLE_PARTITION));
  if (kept.length > 0) {
    // The lend never finished (a quit halfway through): the whole sign-in is
    // still kept, and anything that reached the window is a partial copy.
    if (!(await reach(lent.partition, () => removeGoogleCookies(lent.partition)))) {
      return state;
    }
    next = { ...state, lent: undefined };
    console.log(`google sign-in: dropped an unfinished lend to ${lent.platform}`);
  } else {
    const moved = await moveBetween(lent.partition, GOOGLE_PARTITION);
    if (!moved) return state; // still lent; retried on the next borrow or launch
    next = { ...state, held: moved.signedIn, lent: undefined };
    console.log(
      `google sign-in: back from ${lent.platform} (${moved.count} cookie(s), signed in: ${moved.signedIn})`,
    );
  }
  await store.save(next);
  return next;
}

// lendGoogleSignIn moves the kept Google sign-in into a platform's sign-in
// partition, just before its window opens. With sharing off, for a platform
// that keeps its own (YouTube), or while another window has it, it does
// nothing. Never throws: a sign-in goes ahead without the shared Google
// sign-in rather than not at all.
export function lendGoogleSignIn(
  platform: string,
  login: LoginFlow,
  partition: string,
): Promise<void> {
  return serial(async () => {
    try {
      let state = await store.load();
      if (!state.shared || !sharesGoogleSignIn(login)) return;
      if (borrower !== null) return;
      // Lent to a window this run never opened: a quit or crash cut it short.
      if (state.lent) state = await takeBack(state);
      if (state.lent) return;
      // Recorded before the move, so a quit halfway still finds it.
      state = { ...state, lent: { platform, partition } };
      await store.save(state);
      const moved = await moveBetween(GOOGLE_PARTITION, partition);
      if (moved) {
        borrower = platform;
        // PRIVACY: counts only, never cookie names or values.
        console.log(`google sign-in: lent to ${platform} (${moved.count} cookie(s))`);
      } else {
        // The window goes without it, and keeps any Google sign-in made in it.
        console.warn(`google sign-in: not lent to ${platform}`);
        await store.save({ ...state, lent: undefined });
      }
    } catch (err) {
      console.error(`google sign-in: lending to ${platform} failed`, err);
    }
  });
}

// returnGoogleSignIn moves the Google sign-in a sign-in window ended with back
// to GOOGLE_PARTITION, once the window has closed: the one it borrowed, or one
// made in it. Does nothing for a window that did not borrow.
export function returnGoogleSignIn(platform: string): Promise<void> {
  return serial(async () => {
    if (borrower !== platform) return;
    borrower = null;
    try {
      const state = await store.load();
      if (state.lent?.platform !== platform) return;
      await takeBack(state);
    } catch (err) {
      console.error(`google sign-in: return from ${platform} failed`, err);
    }
  });
}

// recoverGoogleSignIn returns a Google sign-in a quit or crash left lent out.
// Called once at launch.
export function recoverGoogleSignIn(): Promise<void> {
  return serial(async () => {
    try {
      const state = await store.load();
      if (state.lent && borrower === null) await takeBack(state);
    } catch (err) {
      console.error("google sign-in: recovering a lent sign-in failed", err);
    }
  });
}

function view(state: State): GoogleSignInState {
  return { supported: true, shared: state.shared, held: state.shared && state.held };
}

export function getGoogleSignIn(): Promise<GoogleSignInState> {
  return serial(async () => view(await store.load()));
}

// forget deletes the kept Google sign-in, and a lent one from the window that
// has it. The caller holds the queue.
async function forget(state: State): Promise<State> {
  await reach(GOOGLE_PARTITION, () => {
    const s = Session.fromPartition(GOOGLE_PARTITION);
    try {
      s.clearStorageData(SITE_DATA);
    } catch (err) {
      console.error("google sign-in: clearStorageData failed", err);
    }
    s.cookies.clear();
    removeGoogleCookies(GOOGLE_PARTITION);
  });
  const lent = state.lent;
  if (lent) await reach(lent.partition, () => removeGoogleCookies(lent.partition));
  borrower = null;
  const next: State = { ...state, held: false, lent: undefined };
  await store.save(next);
  return next;
}

// setGoogleSignInShared turns sharing on or off. Off forgets the kept Google
// sign-in.
export function setGoogleSignInShared(shared: boolean): Promise<GoogleSignInState> {
  return serial(async () => {
    let state = await store.load();
    if (!shared) state = await forget(state);
    state = { ...state, shared };
    await store.save(state);
    return view(state);
  });
}

// forgetGoogleSignIn deletes the kept Google sign-in; sharing stays on, and
// the next Google sign-in made in a sign-in window is kept instead.
export function forgetGoogleSignIn(): Promise<GoogleSignInState> {
  return serial(async () => view(await forget(await store.load())));
}
