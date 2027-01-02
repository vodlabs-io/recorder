// Shared wire types for every client surface (desktop bun process, desktop
// webview, Web UI). Pure data types only — no runtime imports and no
// platform (electrobun/bun/browser) dependencies. The desktop-only RPC schema
// built on these lives in desktop/src/rpc.ts.

// LiveStatus mirrors the daemon's streamer.Status (the `status` field of the
// view doc in KV `streamer.<p>.<u>.state`).
export type LiveStatus =
  | "unknown"
  // "invalid" is an account never verified as valid. It is the reason an add
  // was rejected, not a state a tracked streamer holds — such a streamer is
  // never kept, so this should not reach a row.
  | "invalid"
  // "unavailable" is an account that WAS valid and is not reachable now:
  // deleted, banned, deactivated, or withheld behind a private or age gate.
  // Still checked, on a slow cadence, because the state is often temporary.
  | "unavailable"
  // "defunct" is an account that stayed unavailable long enough that the cloud
  // stopped checking it. The row stays; only the polling ends.
  | "defunct"
  | "removed"
  | "restricted"
  | "auth_required"
  | "offline"
  | "paused"
  | "live";

// Activity mirrors the daemon-derived activity in the view doc (vlstate
// Activity* constants): the active session state, post-processing, or the
// resting state from the monitor option. "paused" is the streamer pausing
// their own live — distinct from the user disabling recording for them.
export type Activity =
  | "recording"
  | "lagging"
  | "paused"
  | "processing"
  | "moving"
  | "moving_retrying"
  | "monitoring"
  | "idle"
  // Live and set to record, but the download folder has no room. Outranks every
  // other activity: a Broadcast is being lost right now.
  | "blocked_no_space"
  // A recording stopped while the stream was live (recorder restart, crash,
  // record switch off). It resumes into the same VOD if recording restarts
  // before resumeBy, and is finished then otherwise.
  | "interrupted"
  // Kept in the streamer list but left out of the cloud subscription (no room,
  // or the day's quota of new streamers is spent); notWatched says which.
  | "not_watched";

// RecordingStats is the live progress of an active Session.
export type RecordingStats = {
  totalBytes: number;
  durationMs: number;
  speed: number; // bytes per second
};

// StreamerView is one row in the dashboard, mapped 1:1 from the daemon's
// per-streamer view doc (KV `streamer.<p>.<u>.state`).
export type StreamerView = {
  platform: string;
  username: string;
  // Human-facing label for platforms whose username is an opaque id. Mutable
  // and not unique, so it is shown and never keyed on — identity, filters and
  // output paths all stay on username. Undefined means show the username.
  displayName?: string;
  avatarUrl?: string; // re-hosted avatar image URL, if the cloud has one
  liveStatus: LiveStatus;
  monitor: boolean;
  record: boolean; // false = user switched recording off; still monitored
  variant: string; // "" = inherit global default
  outputTemplate: string; // "" = inherit global default
  deletePartFiles: boolean | null; // null = inherit global default
  splitSize: string; // "" = inherit global default; "off" = disabled
  splitDuration: string; // "" = inherit global default; "off" = disabled
  archiveDir: string; // "" = inherit global default; "off" = keep in downloads
  activity: Activity;
  stats: RecordingStats | null;
  addedAt: number | null; // unix seconds; when the streamer was first added
  lastLiveStart: number | null; // unix seconds
  lastLiveDurationSec: number | null;
  // When an interrupted recording stops waiting to resume (unix seconds);
  // null unless activity is "interrupted".
  resumeBy: number | null;
  // Why the cloud isn't watching this streamer; null unless activity is
  // "not_watched".
  notWatched: string | null;
};

export type ConnectionState =
  | "connecting"
  // First-run bootstrap: the daemon binary is being downloaded from GitHub.
  | "downloading"
  | "connected"
  | "disconnected"
  | "no-binary";

export type ConnectionInfo = {
  state: ConnectionState;
  message?: string;
};

// QuitPrompt is pushed (and pullable) when the user asks to quit while the
// daemon still has work in flight: the recording/processing counts the quit
// dialog reports before the daemon is gracefully shut down.
export type QuitPrompt = {
  recording: number;
  processing: number;
};

// AppIntent is a request from the desktop host (a tray menu item) for the UI to
// show something: a screen, and optionally a dialog over it (Add Streamer, or the
// Update tab's confirmation before an install interrupts running work).
export type AppIntent = {
  route: string;
  addStreamer?: boolean;
  confirmInstall?: boolean;
};

// ServiceState is the daemon's view of the VodLabs service. While it is
// unreachable nothing is checked, so no new recording can start; the ones
// already running carry on.
export type ServiceState = {
  reachable: boolean;
  error?: string;
  since: string;
  updated_at: string;
  // Set while the last subscribe failed: streamers added since the last good
  // one are not checked. subscribe_retry_at is when the daemon retries;
  // rate_limited marks a refusal for subscribing too often.
  subscribe_error?: string;
  subscribe_retry_at?: string;
  rate_limited?: boolean;
  // Set while the service refuses the daemon's calls because this machine's
  // clock is that many seconds from its own: nothing can be added or checked
  // until the clock is fixed. Cleared by the next call the service accepts.
  clock_skew_sec?: number;
  // How many streamers the service lets this recorder track; absent until it
  // has said.
  limits?: ServiceLimits;
};

// ServiceLimits mirrors cloud.Limits.
export type ServiceLimits = {
  // The most a recorder may track.
  streamers: number;
  // The most this one may track now, those it tracks already included: less
  // than streamers while other recorders on its network leave it less.
  available: number;
  // How many places those hold.
  network_used: number;
  // How many streamers no one tracks yet may still be added before midnight
  // UTC; absent when that is not limited.
  new_today?: number;
};

export type DaemonMeta = {
  version: string | null;
  recommendedVersion: string | null;
  // True when the service will no longer serve this daemon version: every call
  // but the heartbeat is refused until it updates.
  updateRequired: boolean;
  // True while the service refuses every call from this recorder; blockedUntil
  // is when that ends (unix seconds), null for no set end.
  blocked: boolean;
  blockedUntil: number | null;
  // Whether the daemon can reach the VodLabs service (rides daemon.service);
  // null until the daemon has written it.
  service: ServiceState | null;
  startTime: number | null; // unix seconds
  subscriptionCount: number;
  workerCount: number;
  serverVersion: string | null; // backend build (from heartbeat)
  serverStartedAt: number | null; // backend start, unix seconds
  // Free space per Storage root (rides the daemon.disk_status KV key); null
  // until the daemon has sampled.
  diskStatus: DiskStatus | null;
  // Whether the daemon has an identity yet (rides the daemon.registration KV
  // key); null until the daemon has written it.
  registration: RegistrationState | null;
  // Automatic cleanup's status and statistics (rides the daemon.retention KV
  // key); null until the daemon has published it, and always on a daemon
  // without cleanup.
  retention: RetentionStatus | null;
  // Whether this Recorder is signed in to a VodLabs account (rides the
  // daemon.cloud_account KV key); null until the daemon has written it.
  cloudLinkStatus: CloudLinkStatus | null;
  // The recorder's own proxy (rides the daemon.proxy KV key); null until the
  // daemon has written it.
  proxy: ProxyStatus | null;
};

// ProxyStep is the connection-test step a proxy failed at.
export type ProxyStep = "credentials" | "server" | "socks" | "login" | "connect" | "tls";

// ProxyStatus mirrors the daemon.proxy KV doc: the SOCKS5 proxy set in
// Recorder and whether it works.
export type ProxyStatus = {
  enabled: boolean;
  server?: string; // host:port
  auth?: boolean; // signs in with a username and password
  state: "off" | "checking" | "ok" | "failing";
  step?: ProxyStep;
  error?: string;
  checked_at?: number; // unix seconds
  // The relay on 127.0.0.1 that carries the desktop app's own connections
  // through the proxy, as host:port, or why it isn't running.
  relay?: string;
  relay_error?: string;
  // When a recording was last refused for streaming over WebRTC, which the
  // proxy can't carry (unix seconds).
  webrtc_refused_at?: number;
  // Changes each time the saved setting does, on or off.
  setting_rev?: number;
};

// ProxyState is proxy.get's answer. It never carries the password.
export type ProxyState = {
  enabled: boolean;
  host: string;
  port: number;
  username?: string;
  has_password: boolean;
  // Why a saved username and password can't be read.
  login_error?: string;
  // False where the setting can't be used (a container daemon).
  available: boolean;
  status: ProxyStatus;
};

// ProxySettings is what proxy.set saves and proxy.test tries. A null password
// keeps the saved one; an empty username removes the saved login.
export type ProxySettings = {
  enabled: boolean;
  host: string;
  port: number;
  username: string;
  password: string | null;
};

export type ProxyField = "host" | "port" | "username" | "password";

// ProxySaveResult is proxy.set's or proxy.forget's outcome: the new state, or
// what to correct.
export type ProxySaveResult =
  | { ok: true; state: ProxyState }
  | { ok: false; field?: ProxyField; message: string };

export type ProxyTestResult = {
  ok: boolean;
  step?: ProxyStep;
  error?: string;
  ms: number;
};

// RegistrationState mirrors the daemon's registration KV doc. A daemon needs an
// identity before it can ask the API anything, and obtaining one is the single
// startup step with no fallback — so a first run without a working connection,
// or a start whose keychain is still locked, reports itself here rather than
// looking like an install that does nothing.
export type RegistrationState = {
  registered: boolean;
  // Set, with registered false, when the recorder has an identity but can't
  // read it, as from a keychain that isn't unlocked yet.
  locked?: boolean;
  // The last failure, so the UI can say why instead of sending the user to the
  // logs. Absent once registered.
  error?: string;
  attempts?: number;
  updated_at: string;
};

// CloudLinkStatus mirrors account.State, the daemon.cloud_account KV doc and
// the cloud.link.status answer: whether this Recorder is signed in to a
// VodLabs account. Signing in only lets it share VODs; nothing reaches the
// Recorder from the account.
export type CloudLinkStatus = {
  linked: boolean;
  email?: string;
};

// CloudLinkStart mirrors account.Started (cloud.link.start): the page where
// the user confirms the sign-in, and the code it shows. The daemon watches
// for the confirmation, and the result arrives as cloudLinkStatus.
export type CloudLinkStart = {
  url: string;
  code: string;
  expires_in: number;
};

// SpaceState is a Storage root's space situation.
//
// "unknown" is not zero free space: the root could not be probed at all (an
// offline NAS, an unmounted drive). It needs a different message and a
// different response than a root that is genuinely full.
export type SpaceState = "ok" | "low" | "full" | "unknown";

// StorageRoot mirrors diskspace.Root: one distinct filesystem the daemon writes
// to, reached through one or more download or archive folders.
export type StorageRoot = {
  // The configured folders resolving to this root. Several folders share a root
  // when they are on the same disk; the first names it in the UI.
  paths: string[];
  // Whether the download folder is one of paths. This root losing space stops
  // recordings, so it is treated differently from an archive-only root.
  download: boolean;
  usage: { total_bytes: number; free_bytes: number };
  state: SpaceState;
  // Why the root could not be probed. Present only when state is "unknown".
  error?: string;
};

// StorageRecheck mirrors vlapi.StorageRecheck (storage.recheck): what the
// sample the daemon took for the request found.
export type StorageRecheck = {
  roots: StorageRoot[];
};

// DiskStatus mirrors the daemon's disk_status KV doc.
export type DiskStatus = {
  roots: StorageRoot[];
  // The level the states were classified against, so a client can explain the
  // warning it shows without reading config separately.
  warn_bytes: number;
  sampled_at: string;
};

// PlatformLoginView mirrors the daemon's platformlogin.<platform>.state KV doc
// (platformauth.Status): the NON-SECRET status of a stored third-party platform
// login. It carries NO cookie values — only what the Accounts table renders.
// PRIVACY: it carries no cookie values, and the KV it rides never leaves this
// machine.
export type PlatformLoginView = {
  platform: string;
  account?: string;
  expiresHint: number; // unix seconds, 0 = unknown
  capturedAt: number; // unix seconds
  cookieCount: number;
  healthy: boolean;
  lastCheckedAt: number; // unix seconds, 0 = never checked
  // The platform turns this account itself away: signing in again with it
  // won't help, only a different account. healthy is false with it.
  refused: boolean;
};

export type StreamersSnapshot = {
  streamers: StreamerView[];
  daemon: DaemonMeta;
  accounts: PlatformLoginView[];
  // Encode queue live state (rides the local-only encode.> KV prefix; never
  // bridged to the Dashboard).
  encode: EncodeState;
  // Download queue live state (the local-only download.> KV prefix, likewise).
  downloads: DownloadState;
  // How Recorder's proxy leaves the desktop app's own windows; the app adds it.
  proxyWindows?: ProxyWindows;
  // Every Tag, from the local-only tags.state key. null until the daemon
  // publishes it, which a daemon without Tags never does.
  tags: Tag[] | null;
};

// ProxyWindows is whether the desktop app's sign-in and page windows can open
// under Recorder's proxy.
export type ProxyWindows = {
  // They can use the proxy here, once Recorder starts with it on.
  supported: boolean;
  // Why they can't open now, or null when they can.
  refused: string | null;
};

// DownloadState is the snapshot's Download queue section: the queue's
// revision marker (re-fetch the list when it moves), how many Downloads are
// not finished, and the running ones' progress.
export type DownloadState = {
  queueRev: string | null;
  pending: number;
  progress: DownloadProgress[];
};

// DownloadProgress mirrors download.Progress (the download.progress KV key):
// one running Download.
export type DownloadProgress = {
  id: number;
  stage: "download" | "verify" | "import" | "move";
  have: number;
  size: number;
  // Bytes a second over the last few seconds.
  speed?: number;
  eta_sec?: number;
  // How many Sharers are online for what is still missing.
  sources: number;
};

export type DownloadStatus =
  | "queued"
  | "waiting"
  | "downloading"
  | "paused"
  | "verifying"
  | "done"
  | "failed"
  | "cancelled";

// DownloadJob mirrors download.Download (the download.* endpoints): one
// Shared VOD in the Download queue.
export type DownloadJob = {
  id: number;
  vod: string;
  platform: string;
  username: string;
  display_name?: string;
  title?: string;
  category?: string;
  started_at?: string;
  ended_at?: string;
  duration?: number;
  size: number;
  have: number;
  position: number;
  status: DownloadStatus;
  // Qualifies verifying: "verify", "import" or "move".
  stage?: string;
  // Why it is paused (user, allowance, disk), waiting (sharer, cache,
  // account, network) or failed (withdrawn, not_found, files, verify, import,
  // refused).
  reason?: string;
  error?: string;
  // When a paused or waiting Download tries again by itself.
  resume_at?: string;
  // The VOD's folder once it is imported.
  dir?: string;
  warning?: string;
  created_at: string;
  completed_at?: string;
};

// DownloadAllowance mirrors download.Allowance: the day's allowance as the
// backend last reported it.
export type DownloadAllowance = {
  allowance_bytes: number;
  remaining_bytes: number;
  // Missing once it has passed, until the backend reports the next.
  resets_at?: string;
};

// DownloadQueue mirrors download.Queue (download.list).
export type DownloadQueue = {
  downloads: DownloadJob[];
  paused: boolean;
  // Speed limit in bytes a second; 0 is none.
  rate: number;
  allowance?: DownloadAllowance;
};

// MARK: Tags

// Tag mirrors vlconfig.Tag: a name of the user's own that groups Streamers.
// color is empty for gray. Streamers are canonical (lowercase) keys, whether
// or not the Streamer is tracked.
export type Tag = {
  name: string;
  color?: string;
  streamers: { platform: string; username: string }[];
};

// TagsState mirrors vlapi.TagsState, the value at tags.state: every Tag,
// sorted by name.
export type TagsState = {
  tags: Tag[];
};

// EncodeState is the snapshot's encode section: the queue's revision marker
// (re-fetch the listing when it moves), how many jobs are running or waiting,
// and the running job's live progress.
export type EncodeState = {
  queueRev: string | null;
  // Running + queued. 0 when the daemon hasn't published a count yet.
  pending: number;
  progress: EncodeProgress | null;
};

// EncodeProgress mirrors vlstate.EncodeProgress (the encode.progress KV key).
export type EncodeProgress = {
  job_id: number;
  stage: "encode" | "copy";
  // 0-100, or -1 when indeterminate (unknown total duration).
  percent: number;
  eta_sec?: number;
  speed?: number;
};

// EncodeJob mirrors encoding.Job (the encode.* endpoints): one job in the
// merge/re-encode queue.
export type EncodeJob = {
  id: number;
  type: string; // "merge" | "convert" (vod.webm → H.264 vod.mp4)
  source: string; // "manual" (future: "auto")
  dir: string;
  platform?: string;
  username?: string;
  session_id?: string;
  inputs: string[];
  output: string;
  delete_parts: boolean;
  encoder?: string; // snapshotted preference; "" = auto
  position: number;
  status: "queued" | "running" | "done" | "failed" | "cancelled";
  stage?: "" | "encode" | "copy" | "finalize";
  error?: string;
  warning?: string;
  log_path?: string;
  created_at: number; // unix seconds
  started_at?: number;
  completed_at?: number;
};

// EncodeQueue mirrors encoding.Queue (encode.list).
export type EncodeQueue = {
  jobs: EncodeJob[];
  paused: boolean;
};

// EncoderStatus mirrors encoding.EncoderStatus: one H.264 encoder candidate on
// the daemon's machine (Settings → encoder dropdown).
export type EncoderStatus = {
  id: string;
  name: string;
  available: boolean; // compiled into the embedded ffmpeg build
  working: boolean; // passed a real self-test encode
  hardware: boolean;
};

// EncoderList mirrors vlapi.EncoderList (encode.encoders).
export type EncoderList = {
  selected: string; // "auto" | "software" | encoder id
  encoders: EncoderStatus[];
};

// SetPlatformLoginParams is the "advanced paste" path for storing a platform
// login from a raw Cookie header (Web UI + desktop + CLI). PRIVACY: the header
// is sent only to the LOCAL daemon; it never reaches the vodlabs cloud.
export type SetPlatformLoginParams = {
  platform: string;
  account?: string;
  cookieHeader: string;
};

// ErrorReportsState mirrors vlapi.ErrorReportsState (reports.get / reports.set).
// enabled is null until the user has answered, which is when the app asks;
// available is false in a build that can't send reports (a development build).
export type ErrorReportsState = {
  enabled: boolean | null;
  available: boolean;
};

// BugReportRequest mirrors vlapi.BugReportRequest (reports.bug).
export type BugReportRequest = {
  message: string;
  include_logs: boolean;
  sent_from: "app" | "web" | "cli";
  app_version?: string;
};

// BugReportResult identifies a sent bug report in Sentry.
export type BugReportResult = { id: string };

// UserConfig mirrors vlapi.UserConfig (config.get / config.set).
export type UserConfig = {
  download_dir: string;
  variant: string;
  output_template: string;
  delete_part_files: boolean;
  split_size: string; // "" = no splitting
  split_duration: string; // "" = no splitting
  // Longest gap a restarted recording bridges into the same VOD ("15m");
  // "off" finishes an interrupted recording at once.
  resume_window: string;
  archive_dir: string; // "" = keep VODs in the download folder
  // Read-only folders the VOD Archive also lists VODs from — an archive left on
  // a retired disk, a folder of imports. Never written to: no VOD is
  // moved into one, they carry no free-space warning, and a VOD in one cannot
  // be merged. Absolute and cleaned, so a listed VOD's `root` matches an entry
  // here by exact string comparison.
  scan_dirs: string[];
  // Video encoder for merge/re-encode jobs: "auto" (default), "software"
  // (libx264), or a specific encoder id (e.g. "h264_videotoolbox").
  encoder: string;
  // Free space in GiB below which a Storage root is reported as running low.
  // 0 disables the warning; the hard floors that refuse and stop recording are
  // not affected by it.
  low_space_warn_gb: number;
};

// VODDeleteResult mirrors vlapi.vodDeleteResult: one entry's outcome in a batch
// delete. Failures carry their reason rather than collapsing into a count, so
// the user is told which VODs survived and why (a VOD that started moving after
// it was selected is refused by design).
export type VODDeleteResult = {
  dir: string;
  deleted: boolean;
  error?: string;
};

// VODDeleteManyResponse mirrors vlapi.vodDeleteManyResponse.
export type VODDeleteManyResponse = {
  results: VODDeleteResult[];
  deleted: number;
  failed: number;
};

// VODCancelMovesResponse mirrors vlapi.vodCancelMovesResponse: how many queued
// moves were retired.
export type VODCancelMovesResponse = {
  cancelled: number;
};

// LoginFlow mirrors vlconfig.loginFlow: public metadata for signing in
// to a platform to record login-restricted streams. It carries NO cookie values
// — the login itself is captured by the desktop and stored only on the daemon.
export type LoginFlow = {
  url: string;
  // Page the background refresh reloads to re-mint the jar; falls back to `url`.
  refresh_url?: string;
  cookie_domains?: string[];
  success_url_pattern?: string;
  session_cookie?: string; // cookie whose presence means "signed in" (e.g. sessionid)
  // Local-storage values kept as cookies of the jar (Fansly's session token);
  // see vlconfig.storageCookie.
  storage_cookies?: StorageCookie[];
};

// StorageCookie mirrors vlconfig.storageCookie: the local-storage key (and,
// optionally, a top-level field of its JSON value) copied into a cookie.
export type StorageCookie = {
  key: string;
  field?: string;
  cookie: string;
};

// PlatformInfo mirrors vlconfig.Platform. display_name is the stylized label
// (e.g. "TikTok") shown wherever the UI renders a platform name; when absent,
// callers capitalize `name`.
export type PlatformInfo = {
  name: string;
  display_name?: string;
  // Template for the streamer's live page on this platform, with {username}
  // substituted. When absent, no link is shown.
  channel_url?: string;
  login?: LoginFlow;
  // Set for a platform whose streamers can only be recorded once (pages on
  // sites without their own support): there is no channel to monitor.
  no_monitor?: boolean;
  // Present when the recorder can read who a signed-in user follows there.
  follows?: unknown;
};

// FollowedAccount is one account the user follows on a platform. username is
// in the form streamers are tracked under.
// PRIVACY: a follow list is shown, and kept nowhere.
export type FollowedAccount = {
  username: string;
  name?: string;
  avatar?: string;
  live?: boolean;
};

// FollowsPage mirrors vlapi.FollowsResponse (platformlogin.follows).
export type FollowsPage = {
  accounts: FollowedAccount[];
  // Entries that name no account Recorder could track.
  skipped?: number;
  // Asks for the page after this one; absent on the last.
  next?: string;
};

// FollowsResult is a page, or the daemon's refusal: code "sign_in_needed" when
// the platform has to be signed in to first, or again, and "desktop_needed" when
// only the desktop app can read its list.
export type FollowsResult =
  | { ok: true; page: FollowsPage }
  | { ok: false; code: string; message: string };

// AddStreamersParams adds several streamers in one step (streamer.add_many).
// record_off adds them watched but not recorded.
export type AddStreamersParams = {
  streamers: { platform: string; username: string }[];
  tags?: string[];
  record_off?: boolean;
};

export type AddStreamersResult = {
  results: {
    platform: string;
    username: string;
    result: "added" | "already_added" | "refused";
    // Why it was refused.
    message?: string;
  }[];
};

// CloudInterval mirrors vlapi.CloudInterval: the estimated polling interval for
// one platform. estimatedSeconds/updatedAt are null when no estimate exists yet.
export type CloudInterval = {
  platform: string;
  estimated_seconds: number | null;
  updated_at: number | null; // unix seconds
};

// CloudIntervals mirrors vlapi.CloudIntervals (the cloud.intervals endpoint).
export type CloudIntervals = {
  target_seconds: number;
  intervals: CloudInterval[];
};

// UpdateResult mirrors vlapi.UpdateResponse (the update endpoint). The daemon
// checks for a newer build and, when found, downloads it (or, in a container,
// returns instructions to pull the new image); `message` is human-readable.
export type UpdateResult = {
  daemon_version: string;
  message: string;
  updated: boolean;
  container: boolean;
};

// UpdatePhase is the per-component update lifecycle, shared by the desktop app
// (Electrobun Updater) and the daemon (a downloaded binary the bun process
// spawns). Both are owned by the bun process and pushed to the webview together
// in UpdateState via updateStateChanged.
//   idle        — not checked yet this session
//   checking    — a check is in flight
//   up-to-date  — checked; already on the newest version
//   downloading — a newer version was found and is downloading
//   ready       — downloaded; installUpdates() can install and restart
//   disabled    — updates don't apply here (dev build, container, path override)
//   error       — the check or download failed (see message)
export type UpdatePhase =
  | "idle"
  | "checking"
  | "up-to-date"
  | "downloading"
  | "ready"
  | "disabled"
  | "error";

// AppUpdateStatus is the desktop app's half of the Update tab.
export type AppUpdateStatus = {
  phase: UpdatePhase;
  currentVersion: string; // the running app version (from version.json)
  channel: string; // release channel (e.g. "canary"; "dev" => disabled)
  availableVersion: string | null; // the newer version when one was found
  progress: number | null; // 0–100 while downloading, else null
  message: string | null; // human-readable error/info for the error phase
  build: string | null; // dev builds: the checkout, e.g. "main @ 1a2b3c4, modified"
};

// DaemonUpdateStatus is the daemon's half. availableVersion is the cloud's
// recommended_version (from the heartbeat, via the daemon.upstream_version KV
// key) — the single source of truth for both "an update exists" and which tag
// gets downloaded, so a bad release can be held back.
export type DaemonUpdateStatus = {
  phase: UpdatePhase;
  currentVersion: string;
  availableVersion: string | null;
  progress: number | null;
  message: string | null;
  // container daemons are owned by Docker: the binary can't be swapped in place,
  // so we never download and the tab shows `docker compose pull` instead.
  container: boolean;
};

// InstallPhase tracks the combined install sequence behind the single "Install
// and restart" button. The daemon goes first and the app update is abandoned if
// it fails, so the user is never left with a new app and a broken recorder.
//   idle              — nothing installing
//   restarting-daemon — daemon shutting down / new binary starting
//   installing-app    — Updater.applyUpdate(); the process exits and relaunches
//   error             — the sequence stopped early (see message)
export type InstallPhase =
  | "idle"
  | "restarting-daemon"
  | "installing-app"
  | "error";

// UpdateState is everything the Update tab renders, pushed as one unit so the
// app half, the daemon half and the install sequence can never disagree.
export type UpdateState = {
  app: AppUpdateStatus;
  daemon: DaemonUpdateStatus;
  install: { phase: InstallPhase; message: string | null };
};

// DaemonInfo mirrors vlapi.DaemonInfo (the info endpoint).
// FolderSuggestion mirrors mountinfo.Mount (the config.folders endpoint): a
// folder mounted into a container daemon.
export type FolderSuggestion = {
  path: string;
  writable: boolean;
};

// StartAtLogin is whether the OS will start the recorder when the user logs
// in. `supported` is false where the app has no way to ask (an unknown
// platform, or a host that is not the desktop app at all).
export type StartAtLogin = {
  supported: boolean;
  enabled: boolean;
};

// GoogleSignInState is the desktop app's shared Google sign-in for its
// platform sign-in windows: whether sharing is on, and whether a signed-in
// Google account is kept for them. `supported` is false outside the desktop app.
export type GoogleSignInState = {
  supported: boolean;
  shared: boolean;
  held: boolean;
};

export type DaemonInfo = {
  version: string;
  // Commit the daemon was built from; empty in a build that was not stamped.
  commit?: string;
  os: string;
  arch: string;
  container: boolean;
  nats_url: string;
  cloud_api_url: string;
  cloud_nats_url: string;
  executable_path: string;
  config_file_path: string;
  streamers_file_path: string;
  download_dir: string;
  // Global archive folder; "" when archiving is off.
  archive_dir: string;
  daemon_log_file_path: string;
  session_log_file_path: string;
  processing_log_file_path: string;
  cloud_log_file_path: string;
  scraper_log_file_path: string;
};

// StreamerRef identifies a streamer by platform+username or by url.
export type StreamerRef = {
  platform?: string;
  username?: string;
  url?: string;
};

export type AddStreamerParams = StreamerRef & {
  monitor: boolean; // true → add (continuous); false → record_once (one-shot)
  // Tags the Streamer is given as it is added; missing ones are created.
  tags?: string[];
};

// AddStreamerResult mirrors vlapi.AddResponse: the canonical platform/username
// the streamer was tracked under. A URL add is why it is returned — the daemon
// resolves the pasted URL and discards it, so this is the only way the caller
// learns which streamer it just added.
export type AddStreamerResult = {
  platform: string;
  username: string;
  // Set instead of an identity when the daemon refused to monitor a streamer
  // that can only be recorded once; message is its explanation. The caller
  // offers to record it once.
  refused?: "monitor_unsupported";
  message?: string;
};

// MARK: VOD Archive

// VODState mirrors vodindex's VOD states. "recording" never
// reaches clients (live sessions are suppressed from the VOD Archive).
// "encoding" = a merge/re-encode job is queued or running for the session
// (its copy-back phase surfaces as "moving").
export type VODState = "ready" | "processing" | "moving" | "encoding";

// VODFile mirrors vodindex.File: one produced output file (vod.mp4 / vodN.mp4)
// of a session. Times are RFC3339 strings, omitted when unknown (folders
// without a manifest).
export type VODFile = {
  name: string;
  bytes: number;
  start?: string;
  end?: string;
  duration_sec?: number;
  has_thumb: boolean;
  // The video codec vod.json names ("h264", "hevc"); absent when unknown.
  video_codec?: string;
  // Named in vod.json but gone from disk; left out of the VOD's size.
  missing?: boolean;
};

// VOD mirrors vodindex.VOD: one finished session folder, grouping
// every split file it holds. files is null for sessions still processing that
// haven't produced an output yet.
export type VOD = {
  dir: string;
  root: string;
  platform: string;
  username: string;
  session_id: string;
  start?: string;
  end?: string;
  total_bytes: number;
  duration_sec: number;
  state: VODState;
  // Why a move is not progressing (no_space, unreachable, permission, other).
  // Empty while a move is simply running.
  reason?: MoveFailureReason;
  from_manifest: boolean;
  files: VODFile[] | null;
  // Stream titles the platform reported while the session recorded, oldest
  // first. A long broadcast is usually retitled more than once, so this is a
  // timeline rather than one value. Absent for sessions recorded without a
  // metadata sidecar, and for platforms that report no title.
  titles?: VODTitle[];
  // The last name the platform showed for the streamer during the session.
  // Absent when the sidecar has none.
  display_name?: string;
  // The user's star on this VOD.
  favorite?: boolean;
  // What protects it from cleanup: its own rule, its streamer's, its
  // platform's, or its favorite while "Keep favorites" is on. Absent when
  // nothing does.
  protected_by?: ProtectionSource[];
};

export type ProtectionSource = "vod" | "streamer" | "platform" | "favorite";

// VODPreviews mirrors vlapi's vods.previews response: how one VOD file's
// timeline previews are laid out, and its hover strip (scrub_b64, a JPEG of
// scrub.count tiles of tile size, scrub.cols per row, tile i showing the
// video at scrub.times_ms[i]). portrait marks a three-up thumbnail.
export type VODPreviews = {
  version: number;
  width: number;
  height: number;
  portrait: boolean;
  duration_ms: number;
  interval_ms: number;
  frames: number;
  sheets: number;
  tile: [number, number];
  scrub: { cols: number; count: number; times_ms: number[] };
  codec?: string;
  frame_rate?: number;
  scrub_b64: string;
};

// VODTitle mirrors vodindex.Title: one title a session ran under, and when the
// recorder first saw it.
export type VODTitle = {
  text: string;
  at?: string;
};

// MoveFailureReason mirrors vodmove.Reason.
export type MoveFailureReason =
  | "no_space"
  | "unreachable"
  | "permission"
  | "other";

// VODListPage mirrors vlapi's vods.list response (one page).
export type VODListPage = {
  sessions: VOD[];
  total: number;
  offset: number;
  unavailable_roots: string[] | null;
  scanned_at: string;
  // Content generation of the listing: unchanged across rescans that find
  // nothing new, so clients can skip re-downloading every page. A stringified
  // int64 (unix ns, beyond JS's safe-integer range) — compare for equality,
  // never ordering.
  rev?: string;
  // True when a background rescan is in flight and this listing may be stale or
  // (before the first scan completes) empty.
  scanning?: boolean;
};

// RecordingListResult is the client-side aggregation of every page.
export type RecordingListResult = {
  sessions: VOD[];
  unavailableRoots: string[];
  scannedAt: string;
  // Mirrors VODListPage.scanning: a refresh is in progress and results may be
  // stale/empty. Lets the UI show "scanning" rather than "no VODs".
  scanning: boolean;
};

// SetStreamerOptionsParams is the complete desired option state for a streamer.
// A null / omitted field clears that override (inherits the global default).
export type SetStreamerOptionsParams = StreamerRef & {
  monitor?: boolean | null;
  variant?: string | null;
  output_template?: string | null;
  delete_part_files?: boolean | null;
  split_size?: string | null; // null/omit = inherit; "off" = disable; "2GB" = override
  split_duration?: string | null; // null/omit = inherit; "off" = disable; "1h30m" = override
  archive_dir?: string | null; // null/omit = inherit; "off" = keep in downloads; "/mnt/nas" = override
};


// MARK: Automatic cleanup (retention)

// RetentionPolicy mirrors vlconfig.RetentionConfig, the [retention] section.
// Sizes and ages are strings as typed ("500GiB", "30d"); "" turns one off.
export type RetentionPolicy = {
  enabled: boolean;
  max_age: string;
  max_storage: string;
  min_free_space: string;
  keep_favorites: boolean;
  notify: boolean;
};

export type RetentionReason = "max_age" | "max_storage" | "min_free_space" | "manual" | "external";

// RetentionDisk mirrors retention.DiskOutcome: one Storage root, before and
// after a plan.
export type RetentionDisk = {
  id: string;
  paths: string[];
  known: boolean;
  free_bytes: number;
  total_bytes: number;
  demand_bytes?: number;
  free_after_bytes: number;
};

export type RetentionAttention = { code: string; message: string; path?: string };

// RetentionRun mirrors retention.Run: one cleanup.
export type RetentionRun = {
  id: number;
  trigger: string;
  confirmed: boolean;
  state: "running" | "done" | "paused" | "interrupted";
  started_at: string;
  finished_at?: string;
  planned: number;
  deleted: number;
  failed: number;
  skipped: number;
  planned_bytes: number;
  freed_bytes: number;
  note?: string;
};

// RetentionStatus mirrors retention.Status, the daemon.retention KV doc.
export type RetentionStatus = {
  policy: RetentionPolicy;
  active: boolean;
  paused?: { kind: string; since: string; message: string; vods?: number; bytes?: number };
  running?: { run_id: number; trigger: string; done: number; total: number };
  vods: number;
  bytes: number;
  folders: { path: string; read_only: boolean; vods: number; bytes: number }[];
  scan_vods: number;
  scan_bytes: number;
  disks: RetentionDisk[];
  protected: {
    vods: number;
    bytes: number;
    by_vod: number;
    by_streamer: number;
    by_platform: number;
    by_favorite: number;
  };
  favorites: number;
  due_next: { vods: number; bytes: number };
  due_week: { vods: number; bytes: number };
  last_run?: RetentionRun;
  last_checked_at?: string;
  freed_30d: number;
  next_run_at?: string;
  rate_per_day: number;
  runway_limit_days?: number;
  runway_floor_days?: number;
  unprocessed: { dir: string; bytes: number }[];
  moves: { vods: number; bytes: number; stuck: number; reason?: string };
  missing_marks: number;
  attention: RetentionAttention[];
  forecast_rev: string;
  scanning: boolean;
  updated_at: string;
};

// RetentionItem mirrors retention.Item: one VOD a plan deletes.
export type RetentionItem = {
  key: string;
  dir: string;
  root: string;
  platform: string;
  username: string;
  display_name?: string;
  title?: string;
  duration_sec?: number;
  start?: string;
  end?: string;
  bytes: number;
  reason: RetentionReason;
  summary: string;
};

// RetentionPreview mirrors retention.Preview: what a policy deletes now.
export type RetentionPreview = {
  plan_id?: string;
  policy: RetentionPolicy;
  active: boolean;
  vods: number;
  bytes: number;
  by_reason: { reason: RetentionReason; vods: number; bytes: number }[];
  oldest?: string;
  newest?: string;
  items: RetentionItem[];
  truncated: boolean;
  skipped: {
    protected: number;
    protected_bytes: number;
    fresh: number;
    new_to_archive: number;
    busy: number;
    in_use: number;
    unreachable: number;
    claimed: number;
  };
  warnings: { code: string; message: string; disk?: string }[];
  managed: number;
  archive_bytes: number;
  archive_after_bytes: number;
  disks: RetentionDisk[];
  rate_per_day: number;
  keeps_days?: number;
  scanning: boolean;
};

// RetentionApplyResult mirrors vlapi.retentionApplyResponse. applied is false
// when the policy deletes VODs now and the request didn't confirm them; the
// preview to confirm comes back instead.
export type RetentionApplyResult = {
  applied: boolean;
  preview?: RetentionPreview;
  status?: RetentionStatus;
};

// RetentionForecast mirrors retention.Forecast: when a VOD is expected to be
// deleted, and why.
export type RetentionForecast = {
  key: string;
  dir: string;
  at: string;
  estimate: boolean;
  due_now: boolean;
  reason: RetentionReason;
  summary: string;
};

// RetentionDeletion mirrors retention.Deletion: one history entry.
export type RetentionDeletion = {
  id: number;
  run_id?: number;
  cause: RetentionReason;
  summary: string;
  source?: string;
  key: string;
  dir: string;
  root: string;
  platform: string;
  username: string;
  display_name?: string;
  title?: string;
  start?: string;
  duration_sec?: number;
  bytes: number;
  state: "deleted" | "failed";
  error?: string;
  created_at: string;
  updated_at: string;
};

export type RetentionHistoryQuery = {
  offset?: number;
  limit?: number;
  platform?: string;
  username?: string;
  run_id?: number;
  since?: number;
};

export type RetentionHistoryPage = {
  deletions: RetentionDeletion[];
  runs: RetentionRun[];
  total: number;
};

// ProtectionRule mirrors vlapi.RuleInfo: a platform or streamer rule, with
// what it covers in the VOD Archive.
export type ProtectionRule = {
  scope: "platform" | "streamer";
  platform: string;
  username?: string;
  created_at: string;
  vods: number;
  bytes: number;
};

export type VODMarkResult = { dir: string; ok: boolean; error?: string };

export type VODDeleteOptions = {
  include_protected?: boolean;
  source?: string;
};

// MARK: Sharing

// ShareExclusion mirrors sharing.Exclusion: a platform, a Streamer or one VOD
// (by its session ID, which travels with the folder) the user keeps out of
// Sharing.
export type ShareExclusion =
  | { kind: "platform"; platform: string }
  | { kind: "streamer"; platform: string; username: string }
  | { kind: "vod"; session_id: string };

// ShareVODState is where one VOD stands: being hashed, hashed but not yet
// reported, not shared (reason says why), or the backend's answer.
export type ShareVODState =
  | "preparing"
  | "sharing"
  | "not_shared"
  | "listed"
  | "pending"
  | "refused"
  | "withdrawn";

// ShareVOD mirrors sharing.VODShare: one VOD the last pass looked at.
export type ShareVOD = {
  dir: string;
  platform: string;
  username: string;
  session_id?: string;
  start?: string;
  size: number;
  id?: string;
  state: ShareVODState;
  // Why it is not shared: platform, access, adult, excluded, no_manifest,
  // not_ready, files or copy; or the backend's reason for refusing it.
  reason?: string;
};

// ShareStatus mirrors vlapi.ShareStatus (share.status, share.set,
// share.exclude, share.include): Sharing at a glance, and with vods asked for,
// the VODs the last pass looked at.
export type ShareStatus = {
  enabled: boolean;
  linked: boolean;
  // The backend's reason for taking no shares: not_linked, not_enabled (the
  // closed test) or sharing_suspended.
  blocked?: string;
  last_error?: string;
  last_pass?: string;
  confirmed_at?: string;
  counts: Partial<Record<ShareVODState, number>>;
  // The size of the VODs the backend holds for this Recorder.
  shared_bytes: number;
  preparing: { files: number; bytes: number; done_bytes: number };
  exclusions: ShareExclusion[];
  // How fast VOD files are read for hashing, in bytes a second.
  hash_rate: number;
  // Pieces sent up to the share cache for people downloading what this
  // Recorder shares. Older daemons leave it out.
  uploads?: ShareUploads;
  // A page of the VODs, and how many there are over all pages.
  vods?: ShareVOD[];
  vods_total?: number;
};

// ShareUploads mirrors sharing.UploadStatus.
export type ShareUploads = {
  // The backend's word on the share cache: on or off; absent before the first
  // poll.
  cache?: string;
  // Pieces going up now.
  active: number;
  // Bytes the backend counted from this Recorder today (UTC).
  uploaded_today: number;
  // Since the Recorder started.
  pieces: number;
  bytes: number;
  last_at?: string;
  last_error?: string;
  // The upload limit, in bytes a second.
  rate: number;
};
