import type { StreamerRef } from "../types";

// Subjects are the daemon's NATS micro endpoints (see internal/vlapi/service.go).
// NATS micro subscribes endpoints on their (group-prefixed) name; the service
// name "APIService" is discovery metadata only and is NOT a subject prefix.
export const Subjects = {
  info: "info",
  update: "update",
  shutdown: "shutdown",
  shutdownForce: "shutdown_force",
  platforms: "platforms",
  cloudIntervals: "cloud.intervals",
  cloudLinkStart: "cloud.link.start",
  cloudLinkStatus: "cloud.link.status",
  cloudLinkSignout: "cloud.link.signout",
  shareStatus: "share.status",
  shareSet: "share.set",
  shareExclude: "share.exclude",
  shareInclude: "share.include",
  configGet: "config.get",
  configSet: "config.set",
  // Folders mounted into a container daemon, for folder settings. Local-only.
  configFolders: "config.folders",
  streamerList: "streamer.list",
  streamerAdd: "streamer.add",
  // Adds several at once, by platform and username. LOCAL-ONLY.
  streamerAddMany: "streamer.add_many",
  streamerRecordOnce: "streamer.record_once",
  streamerRemove: "streamer.remove",
  streamerRemoveAll: "streamer.remove_all",
  streamerRecordOff: "streamer.record_off",
  streamerRecordOffAll: "streamer.record_off_all",
  streamerRecordOn: "streamer.record_on",
  streamerRecordOnAll: "streamer.record_on_all",
  streamerCheck: "streamer.check",
  // Finishes an interrupted recording now instead of holding it for a resume.
  streamerFinishRecording: "streamer.finish_recording",
  streamerSetOptions: "streamer.set_options",
  // Samples the Storage roots now, retries moves into the reachable ones and
  // rescans the VOD Archive. Reply: StorageRecheck.
  storageRecheck: "storage.recheck",
  vodsList: "vods.list",
  vodsThumbnail: "vods.thumbnail",
  vodsPreviews: "vods.previews",
  vodsContactSheet: "vods.contact_sheet",
  vodsMediaBase: "vods.media_base",
  vodsDelete: "vods.delete",
  vodsDeleteMany: "vods.delete_many",
  vodsCancelMoves: "vods.cancel_moves",
  // Favorites and protection, and automatic cleanup. LOCAL-ONLY subjects,
  // like encode.*: cleanup can't be turned on or run from the Dashboard.
  vodsMark: "vods.mark",
  retentionStatus: "retention.status",
  retentionPreview: "retention.preview",
  retentionApply: "retention.apply",
  retentionRun: "retention.run",
  retentionForecast: "retention.forecast",
  retentionHistory: "retention.history",
  retentionRules: "retention.rules",
  retentionProtect: "retention.protect",
  // Encode queue (VOD file merging / re-encode jobs). LOCAL-ONLY subjects:
  // deliberately absent from the Dashboard bridge's allowlist
  // (internal/cloud/bridge.go).
  encodeEnqueue: "encode.enqueue",
  encodeList: "encode.list",
  encodeRemove: "encode.remove",
  encodeReorder: "encode.reorder",
  encodeCancel: "encode.cancel",
  encodeRetry: "encode.retry",
  encodePause: "encode.pause",
  encodeResume: "encode.resume",
  encodeEncoders: "encode.encoders",
  // Download queue (Shared VODs fetched from VodLabs). LOCAL-ONLY subjects,
  // like encode.*: nothing outside this machine can make it download.
  downloadEnqueue: "download.enqueue",
  downloadList: "download.list",
  downloadPause: "download.pause",
  downloadResume: "download.resume",
  downloadCancel: "download.cancel",
  downloadRetry: "download.retry",
  downloadRemove: "download.remove",
  downloadReorder: "download.reorder",
  downloadSetRate: "download.set_rate",
  // Third-party platform logins (Accounts UI). PRIVACY: local-only subjects,
  // never added to the Dashboard bridge's allowlist (internal/cloud/bridge.go).
  platformLoginSet: "platformlogin.set",
  platformLoginRemove: "platformlogin.remove",
  platformLoginList: "platformlogin.list",
  platformLoginHealth: "platformlogin.health",
  // Who the user follows on a platform, a page at a time.
  platformLoginFollows: "platformlogin.follows",
  // Error and bug reports. Local-only: the user's answer, and their logs,
  // belong to this machine.
  reportsGet: "reports.get",
  reportsSet: "reports.set",
  reportsBug: "reports.bug",
  // The recorder's own proxy. Local-only: its login belongs to this machine.
  proxyGet: "proxy.get",
  proxySet: "proxy.set",
  proxyTest: "proxy.test",
  proxyForget: "proxy.forget",
  // Tags. LOCAL-ONLY subjects: Tags never leave this machine, so they are
  // never added to the Dashboard bridge's allowlist.
  tagsList: "tags.list",
  tagsAssign: "tags.assign",
  tagsCreate: "tags.create",
  tagsRename: "tags.rename",
  tagsDelete: "tags.delete",
  tagsColor: "tags.color",
} as const;

// FOLLOWS_TIMEOUT_MS sits above the daemon's own bound for a page of the follow
// list (followsTimeout), which has the platform to wait for.
export const FOLLOWS_TIMEOUT_MS = 65_000;

// PROXY_TEST_TIMEOUT_MS sits above the daemon's own bound for a proxy test.
export const PROXY_TEST_TIMEOUT_MS = 25_000;

// STORAGE_RECHECK_TIMEOUT_MS sits just above the daemon's own bound
// (storageRecheckTimeout), which a couple of hung network drives can use up.
export const STORAGE_RECHECK_TIMEOUT_MS = 35_000;

// BUG_REPORT_TIMEOUT_MS covers a bug report with its logs leaving the daemon.
export const BUG_REPORT_TIMEOUT_MS = 45_000;

// PLATFORM_LOGIN_REFRESH_SUBJECT is a plain LOCAL NATS subject (not a micro endpoint)
// the daemon publishes on to ask a running desktop app to refresh a platform's
// login webview jar (see internal/platformlogin.RefreshRequestSubject). Payload:
// { platform: string }. PRIVACY: local-only, like every platformlogin.* subject.
export const PLATFORM_LOGIN_REFRESH_SUBJECT = "platformlogin.refresh";

// PLATFORM_BROWSERFETCH_SUBJECT is a LOCAL NATS request-reply subject the daemon
// uses to ask a running desktop app to execute one HTTP request inside a
// platform's login webview, so the platform's own in-page JS (e.g. TikTok's
// webmssdk) signs it (see internal/browserfetch). Request:
// { platform, url, method?, body?, timeout_ms? }; reply: { status, body?, error? }.
// PRIVACY: local-only — never bridged to the cloud; runs with the webview's own
// cookies.
export const PLATFORM_BROWSERFETCH_SUBJECT = "platform.browserfetch.request";

// PLATFORM_BROWSERFETCH_READY_SUBJECT announces to the daemon that a browser
// context now exists, published once per connection after subscribing above
// (see internal/browserfetch.ReadySubject), so checks the daemon set aside for
// want of one are asked again. Empty payload.
export const PLATFORM_BROWSERFETCH_READY_SUBJECT = "platform.browserfetch.ready";

// PLATFORM_BROWSERSNIFF_SUBJECT is a LOCAL NATS request-reply subject the daemon
// uses to ask a running desktop app to load a page the user asked to record in a
// throwaway browser and report the stream requests its player makes (see
// internal/browserfetch.SniffSubject). Request: { url, timeout_ms? }; reply:
// { title?, candidates: [{ url, format, frame? }], error? }.
// PRIVACY: local-only — never bridged to the cloud; the browser shares nothing
// with the platform login partitions.
export const PLATFORM_BROWSERSNIFF_SUBJECT = "platform.browsersniff.request";

// The KV key the daemon bumps when the VOD Archive's contents change (a VOD
// produced, moved, or deleted). It rides the existing "daemon.>" KV watch, so
// clients get change notifications without a dedicated subscription.
export const VODS_REV_KEY = "daemon.vods_rev";

// A VOD folder on a network drive can take seconds to remove, so this bounds
// one vods.delete_many call's request ceiling (the daemon's vodDeleteManyMax
// caps the batch size).
export const VODS_DELETE_TIMEOUT_MS = 120_000;

// A thumbnail whose sidecar .jpg is missing is generated on demand, which on a
// network drive is far slower than the default request ceiling, and a client
// retry would start another ffmpeg. The daemon bounds its own work slightly
// tighter (vodThumbnailTimeout), so a stuck generation reports an error.
export const VODS_THUMBNAIL_TIMEOUT_MS = 60_000;

// A contact sheet is built on first request like a thumbnail, so previews
// share the same ceiling.
export const VODS_PREVIEWS_TIMEOUT_MS = VODS_THUMBNAIL_TIMEOUT_MS;

// The KV key holding free space per Storage root (DiskStatus JSON). Rides the
// "daemon.>" watch like the keys above, so the desktop app, the Web UI and the
// Dashboard all see it without a dedicated subscription.
export const DISK_STATUS_KEY = "daemon.disk_status";

// The subjects a desktop window may reach through the Bun process's generic
// cleanup proxy, and nothing else.
export const RETENTION_SUBJECTS: ReadonlySet<string> = new Set([
  Subjects.vodsMark,
  Subjects.retentionStatus,
  Subjects.retentionPreview,
  Subjects.retentionApply,
  Subjects.retentionRun,
  Subjects.retentionForecast,
  Subjects.retentionHistory,
  Subjects.retentionRules,
  Subjects.retentionProtect,
]);

// Previews, history pages and protection over a large archive on a network
// drive can take a while; the daemon bounds its own work at a minute.
export const RETENTION_TIMEOUT_MS = 65_000;

// The KV key holding automatic cleanup's status (RetentionStatus JSON). Rides
// the "daemon.>" watch.
export const RETENTION_STATUS_KEY = "daemon.retention";

// The KV key holding whether the daemon has its client identity yet
// (RegistrationState JSON). False before a daemon's first successful
// registration, and while a stored identity can't be read; it keeps either from
// looking like a broken install. Rides the "daemon.>" watch.
export const REGISTRATION_KEY = "daemon.registration";

// Encode-queue KV keys (local-only "encode.>" prefix — mirrored to LOCAL
// clients via DEFAULT_KV_FILTERS, never by the Dashboard bridge). queue_rev bumps
// whenever the queue's contents change; progress carries the running job's
// live EncodeProgress JSON.
export const ENCODE_QUEUE_REV_KEY = "encode.queue_rev";
export const ENCODE_PENDING_KEY = "encode.pending";
export const ENCODE_PROGRESS_KEY = "encode.progress";

// Download-queue KV keys (local-only "download.>" prefix, like encode.>).
// progress carries every running Download's DownloadProgress, as a JSON array.
export const DOWNLOAD_QUEUE_REV_KEY = "download.queue_rev";
export const DOWNLOAD_PENDING_KEY = "download.pending";
export const DOWNLOAD_PROGRESS_KEY = "download.progress";

// The subjects a desktop window may reach through the Bun process's Download
// queue proxy, and nothing else.
export const DOWNLOAD_SUBJECTS: ReadonlySet<string> = new Set([
  Subjects.downloadEnqueue,
  Subjects.downloadList,
  Subjects.downloadPause,
  Subjects.downloadResume,
  Subjects.downloadCancel,
  Subjects.downloadRetry,
  Subjects.downloadRemove,
  Subjects.downloadReorder,
  Subjects.downloadSetRate,
]);

// Adding a link asks VodLabs about it first.
export const DOWNLOAD_TIMEOUT_MS = 25_000;

// refPayload narrows a ref to a single identity form the daemon accepts
// (validateStreamerID rejects "both"). Resolved streamers carry both
// platform/username and url; prefer platform/username since that's how the
// daemon keys streamers.toml. Fall back to url for unresolved url-only entries.
export function refPayload(ref: StreamerRef): StreamerRef {
  if (ref.platform && ref.username) {
    return { platform: ref.platform, username: ref.username };
  }
  if (ref.url) return { url: ref.url };
  return {};
}

// The KV key holding this Recorder's VodLabs account link (CloudLinkStatus
// JSON). Rides the "daemon.>" watch like the keys above, so the account menu
// updates when a sign-in confirmed in the browser completes.
export const CLOUD_ACCOUNT_KEY = "daemon.cloud_account";

// The subjects a desktop window may reach through the Bun process's sign-in
// and Sharing proxy, and nothing else.
export const SHARING_SUBJECTS: ReadonlySet<string> = new Set([
  Subjects.cloudLinkStart,
  Subjects.cloudLinkStatus,
  Subjects.cloudLinkSignout,
  Subjects.shareStatus,
  Subjects.shareSet,
  Subjects.shareExclude,
  Subjects.shareInclude,
]);

// The daemon gives the cloud 15 seconds to answer a sign-in call.
export const SHARING_TIMEOUT_MS = 20_000;

// The KV key holding every Tag (TagsState JSON), under the local-only "tags.>"
// prefix: mirrored to LOCAL clients via DEFAULT_KV_FILTERS, never by the
// Dashboard bridge.
export const TAGS_KEY = "tags.state";

// The subjects a desktop window may reach through the Bun process's Tags
// proxy, and nothing else.
export const TAGS_SUBJECTS: ReadonlySet<string> = new Set([
  Subjects.tagsList,
  Subjects.tagsAssign,
  Subjects.tagsCreate,
  Subjects.tagsRename,
  Subjects.tagsDelete,
  Subjects.tagsColor,
]);
