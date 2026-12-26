// Third-party platform login capture (desktop only).
//
// PRIVACY — READ THIS:
// This module opens a webview to a streaming platform's own login page, lets the
// user sign in, and captures the resulting session cookies (including HttpOnly
// ones, via the native webview cookie store) so the LOCAL daemon can record
// login-restricted streams. The cookies are handed to the daemon over local
// NATS and are NEVER sent to the vodlabs cloud. Only the bun process can do this
// — the React webview cannot read another site's cookies.

import { Session, type Cookie } from "electrobun/main";
import { DaemonError } from "../../../shared/daemon/connection";
import type { DaemonSession } from "../../../shared/daemon/session";
import { Subjects } from "../../../shared/daemon/subjects";
import type { PlatformInfo, LoginFlow, StorageCookie } from "../../../shared/types";
import { COOKIE_PREFIX, SITE_DATA, withLoginView, withPartitionCookies } from "./browser-context";
import { lendGoogleSignIn, returnGoogleSignIn } from "./google-sign-in";
import { enableLoginPopups } from "./login-popups";
import { createPartitionedWindow } from "./partitioned-window";
import { refusedByProxy } from "./proxy-gate";

// DaemonCookie is the cookie shape the daemon's platformlogin.set endpoint
// expects (snake_case, matching internal/platformauth.Cookie's JSON tags).
type DaemonCookie = {
  name: string;
  value: string;
  domain?: string;
  path?: string;
  secure?: boolean;
  http_only?: boolean;
  expires?: number;
};

const LOGIN_WINDOW = { width: 480, height: 760 };

// How long to let the signed-in page settle before capturing its cookies.
// Platforms rotate short-lived auxiliary tokens (e.g. TikTok's msToken) via
// page JS shortly after load, so capturing on the first navigation would
// re-store the previous, stale jar.
const CAPTURE_SETTLE_MS = 3000;

// How often an open login window checks for the session cookie. A sign-in that
// finishes without a navigation (a popup sign-in, an XHR login on a single-page
// app) fires no navigation event to capture on.
const CAPTURE_POLL_MS = 2000;

// Background-refresh tuning. The settle is longer than the interactive one
// because the hidden page loads cold (no user interaction warmed it up) and the
// whole point is waiting for token rotation. The timeout bounds a page that
// never navigates (offline, platform down) — that outcome changes nothing.
const REFRESH_SETTLE_MS = 5000;
const REFRESH_TIMEOUT_MS = 20000;
// A refresh shares one hidden webview per platform with the browser-context
// executor (see withLoginView), so it may have to wait its turn. It waits only
// briefly: a signed fetch holding the view is loading a platform page in this
// same partition, so it freshens the jar anyway, and the next sweep is minutes
// away — yielding beats making a status check wait on a background chore.
const REFRESH_ACQUIRE_MS = 2000;
// The page load's share of REFRESH_TIMEOUT_MS; the settle below runs on top of
// it, so the two together keep a refresh inside that budget. Every step that
// follows is time-bounded too (local NATS requests time out at 5s), which caps
// how long a refresh can hold the shared view at ~30s worst case — the reason
// this path must never grow an unbounded await.
const REFRESH_NAV_TIMEOUT_MS = REFRESH_TIMEOUT_MS - REFRESH_SETTLE_MS;
// Ignore refresh requests for a platform this soon after the previous run.
// Deliberately shorter than the daemon's own 3-min request cooldown; this one
// exists to coalesce the periodic sweep with on-demand daemon requests.
const REFRESH_MIN_INTERVAL_MS = 2 * 60 * 1000;

// Platforms with an interactive login window open right now. Background
// refreshes skip these: the user is mid-sign-in and the interactive capture
// will store a fresher jar than any silent reload could.
const interactiveLogins = new Set<string>();
// Closes each open sign-in window, as if the user had.
const openLoginWindows = new Set<() => void>();
// Platforms with a background refresh in flight, and when each last ran.
const refreshesInFlight = new Set<string>();
const lastRefreshAt = new Map<string, number>();
// How many refreshes in a row must find a login's session cookie gone before
// the login counts as logged out. The login window can miss a cookie it still
// holds, and an Expired the user has to act on must not rest on one look.
const LOGGED_OUT_AFTER = 2;
// How often a logged-out login is looked at again. Each look reloads the
// platform's page, for nothing while the session stays gone.
const LOGGED_OUT_RECHECK_MS = 60 * 60 * 1000;
// The stored logins whose session cookie the last refreshes found gone: how
// many in a row, when the last one was, and when the daemon was told the login
// is logged out, if it was. It holds for one login only: a new one has a
// different captured_at.
type MissingSession = { capturedAt: number; times: number; at: number; toldAt?: number };
const missingSessions = new Map<string, MissingSession>();
// Platforms whose stored login a refresh found no descriptor for, so the skip
// is logged once until a descriptor comes back.
const noDescriptorWarned = new Set<string>();

function partitionFor(platform: string): string {
  return `persist:${platform}`;
}

// findLoginDescriptor returns the platform's login descriptor from the daemon's
// current platform list, or null when that list offers the platform no login.
// A request failure still throws: that is not an answer about the platform.
async function findLoginDescriptor(
  session: DaemonSession,
  platform: string,
): Promise<{ login: LoginFlow; label: string } | null> {
  const platforms = await session.request<PlatformInfo[] | null>(Subjects.platforms);
  const info = (platforms ?? []).find((p) => p.name === platform);
  if (!info?.login) return null;
  return { login: info.login, label: info.display_name || platform };
}

async function loginDescriptor(
  session: DaemonSession,
  platform: string,
): Promise<{ login: LoginFlow; label: string }> {
  const found = await findLoginDescriptor(session, platform);
  if (!found) {
    throw new Error(`platform "${platform}" does not support login`);
  }
  return found;
}

// hostAllowed mirrors vlconfig.loginFlow.AllowsHost: a cookie is kept only if
// its domain belongs to the descriptor's cookie_domains. A sign-in can span
// more than one registrable domain (YouTube's runs on accounts.google.com), and
// the stored jar is replayed WHOLE to every allowed host, so a cookie without an
// attributable domain is dropped. Both native cookie APIs report a domain for
// every cookie.
export function hostAllowed(domains: string[] | undefined, cookieDomain?: string): boolean {
  const allowed = domains ?? [];
  if (allowed.length === 0) return true; // no allowlist declared: nothing to enforce
  if (!cookieDomain) return false; // unattributable, and the jar is not per-host
  const host = cookieDomain.replace(/^\./, "").toLowerCase();
  return allowed.some((d) => {
    const dd = d.replace(/^\./, "").toLowerCase();
    return dd !== "" && (host === dd || host.endsWith("." + dd));
  });
}

// readPartitionCookies returns every cookie of the login partition, whatever its
// site. A read the native side could not make is an empty list, the same as a
// partition with no cookies.
function readPartitionCookies(partition: string): Cookie[] {
  return (
    Session.fromPartition(partition)
      .cookies.get({})
      // Never persist the browser-context executor's transient result cookies:
      // a refresh racing a signed fetch must not capture them into the stored
      // login jar.
      .filter((c) => !c.name.startsWith(COOKIE_PREFIX))
  );
}

// captureCookies picks the login's cookies out of the partition's and returns
// them in the daemon's shape, or null when the user isn't signed in yet (no
// session cookie).
function captureCookies(login: LoginFlow, cookies: Cookie[]): DaemonCookie[] | null {
  const keep = cookies.filter((c) => hostAllowed(login.cookie_domains, c.domain));

  // "Signed in" is decided on the jar we would actually store, not on
  // everything the partition holds. A sign-in that spans two domains leaves
  // cookies we deliberately drop, and judging by those would report a login the
  // daemon then rejects for having no session cookie in it.
  const signedIn = login.session_cookie
    ? keep.some((c) => c.name === login.session_cookie && !!c.value)
    : keep.length > 0;
  if (!signedIn) return null;

  return keep
    .map((c) => ({
      name: c.name,
      value: c.value,
      domain: c.domain,
      path: c.path,
      secure: c.secure,
      http_only: c.httpOnly,
      expires: c.expirationDate ? Math.floor(c.expirationDate) : undefined,
    }));
}

// How long a session-only login cookie is kept in the login webview once
// keepSessionCookies has dated it. Every capture dates it again, so it runs out
// only when the app stays closed this long.
const SESSION_COOKIE_KEEP_S = 30 * 24 * 60 * 60;

// keepSessionCookies dates the login partition's session-only cookies, so the
// webview keeps them when the app quits. Some platforms (SOOP, CHZZK, FC2 Live)
// sign in with a session cookie that has no expiry: the webview drops it when
// the app closes, the refresh at the next launch finds it gone, and a login the
// platform still accepts turned Expired seconds after every launch. Only a
// login whose session cookie is session-only is touched, and only the cookies
// the stored jar keeps (see captureCookies); the platform still ends the
// session when it wants to, which the next refresh sees as before. The daemon
// keeps such a cookie undated in the stored jar (see keepSessionOnly in
// internal/vlapi), so this date never shows as the login's expiry.
//
// sessionOnly says the daemon holds the session cookie undated, so a date the
// webview has for it is one given here. Every capture then dates the cookies
// again: the ones that carry that date, and any the platform has replaced since
// with a new one that has none (Naver does with one of CHZZK's two).
//
// Called only while a webview of the partition is open: on Windows the cookie
// API reaches a partition through one of its views. Returns how many cookies
// it dated.
//
// PRIVACY: the cookies are written back into the same platform's own partition
// they were read from; nothing leaves the webview.
export function keepSessionCookies(
  login: LoginFlow,
  partition: string,
  sessionOnly = false,
  nowMs: number = Date.now(),
): number {
  if (!login.session_cookie) return 0;
  try {
    const s = Session.fromPartition(partition);
    const keep = s.cookies
      .get({})
      .filter((c) => hostAllowed(login.cookie_domains, c.domain))
      .filter((c) => !c.name.startsWith(COOKIE_PREFIX));
    const sessionCookie = keep.find((c) => c.name === login.session_cookie && !!c.value);
    if (!sessionCookie) return 0;
    const given = sessionCookie.expirationDate;
    if (given && !sessionOnly) return 0;
    const expirationDate = Math.floor(nowMs / 1000) + SESSION_COOKIE_KEEP_S;
    let dated = 0;
    let failed = 0;
    for (const c of keep) {
      if (c.expirationDate && c.expirationDate !== given) continue;
      if (s.cookies.set({ ...c, expirationDate }) === false) failed++;
      else dated++;
    }
    if (failed > 0) {
      // PRIVACY: counts only, never cookie names or values.
      console.warn(`platform login: ${failed} session cookie(s) could not be kept (${partition})`);
    }
    // A store can accept a cookie yet keep the one it would replace (WebKit
    // does when the copy lacks the original's HttpOnly), so read the session
    // cookie back: still undated, the login ends with the app.
    const keptSession = s.cookies
      .get({})
      .some(
        (c) =>
          c.name === sessionCookie.name &&
          c.domain === sessionCookie.domain &&
          !!c.expirationDate,
      );
    if (!keptSession) {
      console.warn(`platform login: the session cookie was not kept (${partition})`);
    }
    return dated;
  } catch (err) {
    console.warn(`platform login: keeping session cookies failed (${partition})`, err);
    return 0;
  }
}

// isSessionOnly reports whether the daemon holds a login's session cookie
// undated, from the status it answers a stored login with.
function isSessionOnly(kept: StoredLogin | undefined): boolean {
  return !!kept && !kept.expires_hint;
}

// How long a background refresh waits after copying storage values into
// cookies (see storageCookieScript) before it captures the jar.
const STORAGE_COPY_SETTLE_MS = 500;

// storageCookieScript returns page JS that keeps each of the descriptor's
// local-storage values (Fansly's session token) in a first-party cookie, so the
// native cookie capture picks it up with the rest of the jar; a value that is
// gone (the user signed out) removes its cookie, which is how a refresh sees
// the session end. Empty when the descriptor names none.
//
// PRIVACY: the script runs in the platform's own page and writes the value
// only into that site's own cookie jar; nothing is read out here.
export function storageCookieScript(entries: StorageCookie[] | undefined): string {
  const list = (entries ?? []).filter((e) => e.key && /^[A-Za-z0-9_]+$/.test(e.cookie));
  if (list.length === 0) return "";
  return `(function () {
  var entries = ${JSON.stringify(list)};
  var domain = location.hostname.split(".").slice(-2).join(".");
  entries.forEach(function (e) {
    var v = "";
    try {
      var raw = localStorage.getItem(e.key);
      if (raw && e.field) {
        var obj = JSON.parse(raw);
        v = obj && typeof obj[e.field] === "string" ? obj[e.field] : "";
      } else if (raw) {
        v = raw;
      }
    } catch (err) { v = ""; }
    var attrs = "; domain=" + domain + "; path=/; secure; samesite=lax";
    if (v) {
      document.cookie = e.cookie + "=" + encodeURIComponent(v) + attrs + "; max-age=31536000";
    } else if (document.cookie.indexOf(e.cookie + "=") !== -1) {
      document.cookie = e.cookie + "=" + attrs + "; max-age=0";
    }
  });
})();`;
}

function eventUrl(e: unknown): string {
  const detail = (e as { data?: { detail?: unknown } })?.data?.detail;
  return typeof detail === "string" ? detail : "";
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

// daemonHasLogin reports whether the daemon currently stores a login for the
// platform.
async function daemonHasLogin(
  session: DaemonSession,
  platform: string,
): Promise<boolean> {
  return (await daemonLogin(session, platform)) !== null;
}

// StoredLogin is the part of the daemon's non-secret login status read here.
type StoredLogin = {
  platform: string;
  captured_at: number;
  healthy: boolean;
  // When a check, or a refresh, last judged the login (unix seconds).
  last_checked_at?: number;
  // The login was pasted as a Cookie header. Absent from an older daemon.
  pasted?: boolean;
  // When the login runs out (unix seconds). Absent when the platform set no
  // date, as for a session-only session cookie.
  expires_hint?: number;
};

// daemonLogin returns the daemon's stored login status for the platform, or
// null when it holds none (or cannot be asked).
async function daemonLogin(
  session: DaemonSession,
  platform: string,
): Promise<StoredLogin | null> {
  try {
    return await askDaemonLogin(session, platform);
  } catch {
    return null;
  }
}

async function askDaemonLogin(
  session: DaemonSession,
  platform: string,
): Promise<StoredLogin | null> {
  const logins = await session.request<StoredLogin[] | null>(
    Subjects.platformLoginList,
  );
  return (logins ?? []).find((l) => l.platform === platform) ?? null;
}

// cannotReadLogins reports whether the daemon answered that it holds logins it
// can't read: locked until the user unlocks their keychain, or unreadable until
// they sign in again. The message says which, and what to do.
export function cannotReadLogins(err: unknown): err is DaemonError {
  return (
    err instanceof DaemonError &&
    (err.code === "logins_locked" || err.code === "logins_unreadable")
  );
}

// wipePartition clears the login partition's web data. The data can only be
// reached through one of the partition's live webviews (on Windows, clearing
// without one does nothing and the jar reads empty), so its hidden view is
// opened for it. Returns whether the jar ended up empty; a view that can't be
// opened leaves the data in place.
async function wipePartition(partition: string): Promise<boolean> {
  try {
    return await withPartitionCookies(partition, () => clearPartition(partition));
  } catch (err) {
    console.error(`platform login: no view to wipe with (${partition})`, err);
    return false;
  }
}

// clearPartition is wipePartition's work, run while a webview of the partition
// is live. clearStorageData alone doesn't reliably clear cookies, so this also
// clears the cookie jar explicitly, then removes any survivors one by one.
function clearPartition(partition: string): boolean {
  const s = Session.fromPartition(partition);
  try {
    s.clearStorageData(SITE_DATA);
  } catch (err) {
    console.error(`platform login: clearStorageData failed (${partition})`, err);
  }
  try {
    s.cookies.clear();
  } catch (err) {
    console.error(`platform login: cookie clear failed (${partition})`, err);
  }
  try {
    for (const c of s.cookies.get({})) {
      const host = (c.domain ?? "").replace(/^\./, "");
      if (!host) continue;
      s.cookies.remove(`https://${host}${c.path ?? "/"}`, c.name);
    }
    const left = s.cookies.get({}).length;
    if (left > 0) {
      console.error(
        `platform login: ${left} cookie(s) survived the wipe (${partition})`,
      );
      return false;
    }
    return true;
  } catch (err) {
    console.error(`platform login: wipe verification failed (${partition})`, err);
    return false;
  }
}

// runPlatformLogin opens the platform's login page in an isolated webview,
// watches for a completed sign-in, captures the cookies, and stores them on the
// daemon. Resolves true once a login was captured, false if the user closed the
// window first. Rejects without opening the window while the daemon's stored
// logins are locked: it couldn't store this one either.
export async function runPlatformLogin(
  session: DaemonSession,
  platform: string,
  fresh = false,
): Promise<boolean> {
  const refused = refusedByProxy();
  if (refused) throw new Error(refused);
  const { login, label } = await loginDescriptor(session, platform);
  const partition = partitionFor(platform);
  const successRe = login.success_url_pattern
    ? new RegExp(login.success_url_pattern)
    : null;

  // The window opens on a real login page unless the daemon holds a healthy
  // login for the platform. With no login stored (a first sign-in, or right
  // after sign-out) the user is choosing an account, and a leftover webview
  // session would be captured at once as the account they just signed out of.
  // With an expired login ("Sign in again"), a session left in the window is
  // the one the platform turned away; so it is when the caller asks for a fresh
  // one, whatever the stored login's health.
  const stored = await askDaemonLogin(session, platform).catch((err) => {
    // Unreadable ones don't stop a sign-in: it replaces them.
    if (cannotReadLogins(err) && err.code === "logins_locked") throw err;
    return null;
  });
  if (fresh || !stored?.healthy) {
    await wipePartition(partition);
  }
  // With sharing on, the window starts signed in to Google.
  await lendGoogleSignIn(platform, login, partition);

  interactiveLogins.add(platform);
  return await new Promise<boolean>((resolve) => {
    let settled = false;
    const frame = { x: 0, y: 0, width: LOGIN_WINDOW.width, height: LOGIN_WINDOW.height };

    // Dedicated partition so the login's own web data is isolated and sign-out
    // can wipe exactly it. sandbox: true — untrusted remote content, no RPC.
    // The login page is the window's OWN webview: a partitioned view added on
    // top of one is never painted on Windows (see partitioned-window.ts).
    const { win, view } = createPartitionedWindow(
      {
        title: `Sign in to ${label}`,
        frame,
        url: login.url,
        sandbox: true,
      },
      partition,
    );
    enableLoginPopups(view);

    // Set when the window is already gone because the user closed it. Tearing
    // it down again from here is a no-op at best: the native side reports the
    // handle as invalid and falls back to destroying an already-destroyed
    // window.
    let windowGone = false;

    const finish = (ok: boolean): void => {
      if (settled) return;
      settled = true;
      interactiveLogins.delete(platform);
      openLoginWindows.delete(close);
      clearInterval(poll);
      if (!windowGone) {
        try {
          view.remove();
        } catch {
          /* already gone */
        }
        try {
          win.close();
        } catch {
          /* already closed */
        }
      }
      void returnGoogleSignIn(platform);
      resolve(ok);
    };

    // Platforms that keep their session in local storage get it copied into a
    // cookie on every check; the copy lands by the next poll.
    const storageScript = storageCookieScript(login.storage_cookies);

    let capturePending = false;
    const tryCapture = (url: string): void => {
      if (settled || capturePending) return;
      if (storageScript) {
        try {
          view.executeJavascript(storageScript);
        } catch {
          /* page not ready yet; the next poll retries */
        }
      }
      // A sign-in is detected when a session cookie is present, or (fallback)
      // the post-login URL matches the descriptor's success pattern.
      let cookies = captureCookies(login, readPartitionCookies(partition));
      if (!cookies && successRe?.test(url)) {
        cookies = captureCookies(login, readPartitionCookies(partition));
      }
      if (!cookies || cookies.length === 0) return;

      // Signed in — but don't store this jar yet: let the page settle and
      // re-capture, so freshly rotated tokens are included (see
      // CAPTURE_SETTLE_MS). Especially matters when the window opened already
      // signed in, where the first capture is the stale previous jar.
      capturePending = true;
      setTimeout(() => {
        void (async () => {
          if (settled) return; // user closed the window during the settle
          // A page that signed out during the settle (a platform ends a session
          // it no longer accepts once its page loads) leaves nothing to store:
          // the window stays open for the user to sign in.
          const fresh = captureCookies(login, readPartitionCookies(partition));
          if (!fresh) {
            capturePending = false;
            return;
          }
          try {
            // PRIVACY: cookies go ONLY to the local daemon over local NATS.
            const kept = await session.request<StoredLogin | undefined>(
              Subjects.platformLoginSet,
              { platform, cookies: fresh, sign_in: true },
            );
            keepSessionCookies(login, partition, isSessionOnly(kept));
            finish(true);
          } catch (err) {
            console.error("platform login: failed to store cookies", err);
            finish(false);
          }
        })();
      }, CAPTURE_SETTLE_MS);
    };

    view.on("did-navigate", (e) => tryCapture(eventUrl(e)));
    view.on("did-navigate-in-page", (e) => tryCapture(eventUrl(e)));
    view.on("did-commit-navigation", (e) => tryCapture(eventUrl(e)));
    const poll = setInterval(() => tryCapture(""), CAPTURE_POLL_MS);
    // User closed the window before signing in.
    win.on("close", () => {
      windowGone = true;
      finish(false);
    });
    const close = (): void => finish(false);
    openLoginWindows.add(close);
  });
}

// closeLoginWindows closes every open sign-in window without storing anything.
export function closeLoginWindows(): void {
  for (const close of [...openLoginWindows]) close();
}

export type RefreshResult = "refreshed" | "unconfirmed" | "logged_out" | "skipped" | "failed";

// refreshPlatformLogin silently reloads the platform's page in the pooled
// hidden login webview (withLoginView) and re-stores the captured jar on the
// daemon. Captured jars go stale within tens of minutes (TikTok's msToken stops
// rotating), and only a webview page load can freshen them. Called by the
// periodic scheduler and by daemon "platformlogin.refresh" messages (see
// index.ts).
//
// Outcomes:
//   "refreshed"  — fresh jar captured and stored (platformlogin.set also nudges
//                  the daemon's walled streamers, closing the unlock loop);
//   "unconfirmed" — the page loaded but the session cookie is gone. Changes
//                  nothing until LOGGED_OUT_AFTER refreshes in a row say so;
//   "logged_out" — they did: the platform ended the session. This is the ONE
//                  logged-out signal TikTok gives us, so it flips the Accounts
//                  row to "Expired" via platformlogin.health. A later refresh
//                  that finds the session again takes that back;
//   "skipped"    — the login was pasted, so the login window never held it;
//                  interactive login open, refresh already running, ran too
//                  recently, the login was found logged out a short while ago,
//                  the daemon's platform list offers the platform no login, or
//                  the shared login view was busy with a signed fetch;
//   "failed"     — the page never loaded (offline, platform down) or the
//                  window's cookies could not be read. Changes nothing:
//                  neither is a login failure.
//
// PRIVACY: like the interactive path, captured cookies go ONLY to the local
// daemon over local NATS. Nothing here talks to the vodlabs cloud.
export async function refreshPlatformLogin(
  session: DaemonSession,
  platform: string,
): Promise<RefreshResult> {
  if (interactiveLogins.has(platform) || refreshesInFlight.has(platform) || refusedByProxy()) {
    return "skipped";
  }
  const last = lastRefreshAt.get(platform);
  if (last !== undefined && Date.now() - last < REFRESH_MIN_INTERVAL_MS) {
    return "skipped";
  }
  // Only refresh logins the daemon still holds. Without this, a refresh racing
  // a sign-out would capture the not-yet-wiped partition and re-store the login
  // the user just removed.
  const stored = await daemonLogin(session, platform);
  // A pasted login lives only in the daemon. The window holds no session for it,
  // or that of an earlier sign-in, which must not replace what the user pasted.
  if (!stored || stored.pasted) return "skipped";
  let missing = missingSessions.get(platform);
  if (missing && missing.capturedAt !== stored.captured_at) missing = undefined;
  if (missing?.toldAt !== undefined && Date.now() - missing.at < LOGGED_OUT_RECHECK_MS) {
    return "skipped";
  }

  // A stored login can outlive the platform's place in the daemon's list: the
  // list follows the service (which can offer a platform only from some daemon
  // version on), while the login store stays on disk across daemon builds and
  // runs. With no descriptor there is no page to refresh and the daemon does
  // not use the login, so this is a skip, not an error report on every sweep.
  let login: LoginFlow;
  try {
    const found = await findLoginDescriptor(session, platform);
    if (!found) {
      if (!noDescriptorWarned.has(platform)) {
        noDescriptorWarned.add(platform);
        console.warn(
          `login refresh (${platform}): the daemon's platform list offers no login for it; skipping`,
        );
      }
      return "skipped";
    }
    noDescriptorWarned.delete(platform);
    ({ login } = found);
  } catch (err) {
    console.error(`login refresh (${platform}): platform list request failed`, err);
    return "failed";
  }

  refreshesInFlight.add(platform);
  const partition = partitionFor(platform);

  try {
    const result = await withLoginView<RefreshResult>(
      platform,
      REFRESH_ACQUIRE_MS,
      async (view) => {
        // Only a run that got the view counts against the interval. Stamping it
        // earlier would let a refresh that never loaded a page suppress the next
        // sweep, so a busy stretch could starve the jar of refreshes entirely.
        lastRefreshAt.set(platform, Date.now());

        try {
          // The platform's own page, not necessarily the sign-in page — see
          // LoginFlow.refresh_url.
          await view.navigate(login.refresh_url || login.url, REFRESH_NAV_TIMEOUT_MS);
        } catch (err) {
          // Offline, or the platform is down. Not a login failure.
          console.warn(`login refresh (${platform}): page did not load`, err);
          return "failed";
        }

        // The page is up. Let its JS settle (token rotation) before capturing.
        await sleep(REFRESH_SETTLE_MS);

        // Bring local-storage values into the jar (or drop the ones the
        // platform cleared) before it is captured.
        const storageScript = storageCookieScript(login.storage_cookies);
        if (storageScript) {
          view.run(storageScript);
          await sleep(STORAGE_COPY_SETTLE_MS);
        }

        // The user may have signed out while this page was loading — never
        // re-store (or health-flag) a login that no longer exists.
        if (!(await daemonHasLogin(session, platform))) return "skipped";

        const held = readPartitionCookies(partition);
        if (held.length === 0) {
          // The page that just loaded leaves cookies of its own, signed in or
          // not, so an empty jar is one that could not be read.
          console.warn(`login refresh (${platform}): the login window's cookies read empty`);
          return "failed";
        }
        const cookies = captureCookies(login, held);
        try {
          if (cookies && cookies.length > 0) {
            // PRIVACY: cookies go ONLY to the local daemon over local NATS.
            const kept = await session.request<StoredLogin | undefined>(
              Subjects.platformLoginSet,
              { platform, cookies },
            );
            keepSessionCookies(login, partition, isSessionOnly(kept));
            // The daemon keeps the health of a login stored again, so an
            // Expired this refresh reported is its own to take back. One a
            // signed-in check gave since is not.
            if (
              missing?.toldAt !== undefined &&
              (stored.last_checked_at ?? 0) * 1000 <= missing.toldAt
            ) {
              await session.request(Subjects.platformLoginHealth, { platform, healthy: true });
            }
            missingSessions.delete(platform);
            return "refreshed";
          }
          // The page loaded and the session cookie is gone from the jar the
          // platform itself just rewrote.
          const times = (missing?.times ?? 0) + 1;
          let toldAt = missing?.toldAt;
          if (times < LOGGED_OUT_AFTER) {
            // PRIVACY: a count only, never cookie names or values.
            console.warn(
              `login refresh (${platform}): no session cookie among the login window's ${held.length}`,
            );
          } else if (toldAt === undefined) {
            // Tell the daemon, so the Accounts UI shows "Expired — sign in again".
            await session.request(Subjects.platformLoginHealth, { platform, healthy: false });
            toldAt = Date.now();
          }
          missingSessions.set(platform, {
            capturedAt: stored.captured_at,
            times,
            at: Date.now(),
            toldAt,
          });
          return times < LOGGED_OUT_AFTER ? "unconfirmed" : "logged_out";
        } catch (err) {
          console.error(`login refresh (${platform}): daemon request failed`, err);
          return "failed";
        }
      },
    );
    // null: a signed fetch held the view for the whole acquire window.
    return result ?? "skipped";
  } catch (err) {
    console.error(`login refresh (${platform}): no login view`, err);
    return "failed";
  } finally {
    refreshesInFlight.delete(platform);
  }
}

// signOutPlatform removes the stored login from the daemon AND wipes the login
// webview's own session data, so signing out leaves nothing behind on-device
// and the next sign-in gets a real login page (account switching). A failed
// wipe is logged and self-heals: runPlatformLogin re-wipes before a fresh
// sign-in.
export async function signOutPlatform(
  session: DaemonSession,
  platform: string,
): Promise<void> {
  await session.request(Subjects.platformLoginRemove, { platform });
  await wipePartition(partitionFor(platform));
}
