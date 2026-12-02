import { expiredLogins } from "../../../shared/daemon/logins";
import { countPendingWork } from "../../../shared/daemon/pending-work";
import type {
  ConnectionInfo,
  EncodeQueue,
  StorageRoot,
  StreamersSnapshot,
  StreamerView,
  UpdateState,
} from "../../../shared/types";
import { formatBytes, formatList, formatPercent, formatSpeed } from "../../../shared/i18n/format";
import { defaultVariables } from "../../../shared/i18n/languages";
import { i18n, locale } from "./i18n";

const t = i18n.getFixedT(null, "desktop", "tray");

// MARK: Tray menu
// ---------------------------------------------------------------------------
// What the tray menu says, as a pure function of the app's state: anything
// needing the user's attention first, then the current figures, then the quick
// actions. Every status row opens the screen that deals with it.
// ---------------------------------------------------------------------------

export const TRAY_OPEN = "open";
export const TRAY_ADD_STREAMER = "add-streamer";
export const TRAY_OPEN_RECORDINGS = "open-recordings";
export const TRAY_PAUSE_ENCODING = "pause-encoding";
export const TRAY_RESUME_ENCODING = "resume-encoding";
export const TRAY_INSTALL_UPDATE = "install-update";
export const TRAY_QUIT = "quit";
const ROUTE_PREFIX = "route:";

// trayActionRoute is the screen a status row opens, or null for any other action.
export function trayActionRoute(action: string): string | null {
  return action.startsWith(ROUTE_PREFIX) ? action.slice(ROUTE_PREFIX.length) : null;
}

const DASHBOARD = "#/dashboard";
const ENCODING = "#/encoding";
const ACCOUNTS = "#/accounts";
const FILES = "#/settings/files";
const UPDATE = "#/update";

// Keeps the end of a path, the part that tells folders apart, at a width a menu
// can show.
const MAX_PATH_LABEL = 40;
const MAX_NAMED_LOGINS = 3;

export type TrayMenuItem =
  | { type: "normal"; label: string; action: string; enabled?: boolean }
  | { type: "separator" };

export type TrayMenuInput = {
  connection: ConnectionInfo;
  snapshot: StreamersSnapshot;
  update: UpdateState;
  // The last encode queue listing; null until the daemon has answered one.
  encodeQueue: EncodeQueue | null;
  // Display names by platform key. A platform missing here shows its key.
  platformNames: ReadonlyMap<string, string>;
  // False when the recordings aren't on this machine's filesystem as the daemon
  // names them (a containerized daemon's paths are its own).
  canOpenRecordings: boolean;
  // Whether rows may carry figures that change every few seconds, which rebuilds
  // the menu just as often. Only some platforms can replace a menu while it is
  // open (see the MARK: Tray comment in index.ts).
  liveFigures: boolean;
};

export type TrayMenu = {
  items: TrayMenuItem[];
  // One line for the icon's hover tooltip, where the platform has one.
  tooltip: string;
  // How many rows ask something of the user, for the icon's badge and tooltip.
  attention: number;
};

function pathLabel(path: string): string {
  if (path.length <= MAX_PATH_LABEL) return path;
  return `…${path.slice(-(MAX_PATH_LABEL - 1))}`;
}

function rootLabel(root: StorageRoot): string {
  return pathLabel(root.paths[0] ?? t("unset"));
}

function connectionRow(connection: ConnectionInfo): TrayMenuItem | null {
  const row = (label: string): TrayMenuItem => ({
    type: "normal",
    label,
    action: ROUTE_PREFIX + DASHBOARD,
  });
  switch (connection.state) {
    case "connected":
      return null;
    case "connecting":
      return row(t("connecting"));
    case "downloading":
      return row(t("downloading"));
    case "no-binary":
      return row(`⚠ ${t("missing")}`);
    case "disconnected":
      return row(`⚠ ${t("notConnected")}`);
  }
}

// attentionRows lists what the user has to deal with, most urgent first.
function attentionRows({
  snapshot,
  update,
  encodeQueue,
  platformNames,
  liveFigures,
}: TrayMenuInput): TrayMenuItem[] {
  const rows: TrayMenuItem[] = [];
  const add = (label: string, route: string) =>
    rows.push({ type: "normal", label: `⚠ ${label}`, action: ROUTE_PREFIX + route });
  const { daemon, streamers, accounts } = snapshot;

  if (daemon.updateRequired) add(t("updateRequired"), UPDATE);
  if (daemon.blocked) {
    add(t("blocked"), DASHBOARD);
  } else if (daemon.registration && !daemon.registration.registered) {
    add(t("register"), DASHBOARD);
  } else if (daemon.service?.clock_skew_sec) {
    add(t("clock"), DASHBOARD);
  } else if (daemon.service && !daemon.service.reachable) {
    add(t("unreachable"), DASHBOARD);
  } else if (daemon.service?.subscribe_error) {
    add(t("subscribe"), DASHBOARD);
  }

  const blocked = streamers.filter((s) => s.activity === "blocked_no_space").length;
  if (blocked > 0) {
    add(t("noSpace", { count: blocked }), FILES);
  }
  const roots = daemon.diskStatus?.roots ?? [];
  for (const r of roots) {
    if (r.state === "full") add(t("outOfSpace", { path: rootLabel(r) }), FILES);
  }
  for (const r of roots) {
    if (r.state === "unknown") add(t("unavailable", { path: rootLabel(r) }), FILES);
  }
  for (const r of roots) {
    if (r.state !== "low") continue;
    add(
      liveFigures
        ? t("lowFree", { path: rootLabel(r), free: formatBytes(r.usage.free_bytes, locale()) })
        : t("low", { path: rootLabel(r) }),
      FILES,
    );
  }

  const moving = streamers.filter((s) => s.activity === "moving_retrying").length;
  if (moving > 0) {
    add(t("cantMove", { count: moving }), FILES);
  }

  const expired = expiredLogins(accounts);
  if (expired.length > 0) {
    const names = expired.map((a) => platformNames.get(a.platform) ?? a.platform);
    const shown = formatList(names.slice(0, MAX_NAMED_LOGINS), locale(), "unit");
    const more = names.length - MAX_NAMED_LOGINS;
    add(
      more > 0
        ? t("expiredMore", { count: names.length, names: shown, more })
        : t("expired", { count: names.length, names: shown }),
      ACCOUNTS,
    );
  }
  const signIn = streamers.filter((s) => s.liveStatus === "auth_required").length;
  if (signIn > 0) {
    add(t("signIn", { count: signIn }), ACCOUNTS);
  }

  const failed = encodeQueue?.jobs.filter((j) => j.status === "failed").length ?? 0;
  if (failed > 0) add(t("encodeFailed", { count: failed }), ENCODING);

  if (update.install.phase === "error") add(t("installFailed"), UPDATE);
  const updateItem = updateRow(update);
  if (updateItem) rows.push(updateItem);
  return rows;
}

// updateRow covers the same versions the Update tab's badge does, and offers the
// install under the same rule as the tab's button: something is ready and neither
// half is still settling, so a pair mid-download can't be installed twice.
function updateRow({ app, daemon, install }: UpdateState): TrayMenuItem | null {
  const row = (label: string, action: string): TrayMenuItem => ({ type: "normal", label, action });
  if (install.phase === "restarting-daemon" || install.phase === "installing-app") {
    return row(t("installing"), ROUTE_PREFIX + UPDATE);
  }
  const version = app.availableVersion ?? daemon.availableVersion;
  if (version === null) return null;
  const halves = [app, daemon];
  const settling = halves.some((h) => h.phase === "checking" || h.phase === "downloading");
  return !settling && halves.some((h) => h.phase === "ready")
    ? row(t("install", { version }), TRAY_INSTALL_UPDATE)
    : row(t("available", { version }), ROUTE_PREFIX + UPDATE);
}

// isLive matches when the dashboard calls a streamer live: one with both
// monitoring and recording off is no longer checked, so its status is stale.
function isLive(s: StreamerView): boolean {
  return s.liveStatus === "live" && (s.monitor || s.record);
}

function isRecordingNow(s: StreamerView): boolean {
  return s.activity === "recording" || s.activity === "lagging" || s.activity === "paused";
}

function recordingLabel(streamers: StreamerView[], liveFigures: boolean): string {
  const { recording } = countPendingWork(streamers);
  if (recording === 0) return t("notRecording");
  if (!liveFigures) return t("recording", { count: recording });
  return t("recordingSpeed", { count: recording, speed: totalSpeed(streamers) });
}

function totalSpeed(streamers: StreamerView[]): string {
  const total = streamers.reduce((sum, s) => sum + (s.stats?.speed ?? 0), 0);
  return formatSpeed(total, locale());
}

function liveLabel(streamers: StreamerView[]): string {
  const live = streamers.filter(isLive);
  if (live.length === 0) return t("noLive");
  const notRecording = live.filter((s) => !isRecordingNow(s)).length;
  return notRecording > 0
    ? t("liveNotRecording", { live: live.length, count: notRecording })
    : t("live", { count: live.length });
}

function encodingLabel(
  { pending, progress }: StreamersSnapshot["encode"],
  paused: boolean,
  liveFigures: boolean,
): string {
  if (pending === 0) return paused ? t("encodeEmptyPaused") : t("encodeEmpty");
  const queued = pending - (progress ? 1 : 0);
  if (!progress) {
    return paused ? t("encodePausedQueued", { count: queued }) : t("encodeQueued", { count: queued });
  }
  const parts = [
    liveFigures && progress.percent >= 0
      ? t("encodingPercent", { percent: formatPercent(Math.round(progress.percent), locale()) })
      : t("encoding"),
  ];
  if (queued > 0) parts.push(t("queued", { count: queued }));
  if (paused) parts.push(t("paused"));
  return parts.join(" · ");
}

function statRows({ snapshot, encodeQueue, liveFigures }: TrayMenuInput): TrayMenuItem[] {
  const { streamers, encode } = snapshot;
  const row = (label: string, route: string): TrayMenuItem => ({
    type: "normal",
    label,
    action: ROUTE_PREFIX + route,
  });
  const rows = [
    row(recordingLabel(streamers, liveFigures), DASHBOARD),
    row(liveLabel(streamers), DASHBOARD),
  ];
  const { processing } = countPendingWork(streamers);
  if (processing > 0) rows.push(row(t("processing", { count: processing }), DASHBOARD));
  rows.push(row(encodingLabel(encode, encodeQueue?.paused ?? false, liveFigures), ENCODING));
  return rows;
}

function tooltip(input: TrayMenuInput, attention: number): string {
  if (input.connection.state !== "connected") return defaultVariables.app;
  const { streamers } = input.snapshot;
  const { recording } = countPendingWork(streamers);
  const parts = [
    recording > 0
      ? t("tooltipRecording", { count: recording, speed: totalSpeed(streamers) })
      : t("tooltipNotRecording"),
    t("live", { count: streamers.filter(isLive).length }),
  ];
  if (attention > 0) parts.push(t("tooltipAttention", { count: attention }));
  return t("tooltip", { status: formatList(parts, locale(), "unit") });
}

// encodingAction pauses a queue with work in it. A paused queue can always be
// resumed, even empty, because it would otherwise hold back the next job added.
function encodingAction({ snapshot, encodeQueue }: TrayMenuInput): TrayMenuItem[] {
  if (encodeQueue?.paused) {
    return [{ type: "normal", label: t("resumeEncoding"), action: TRAY_RESUME_ENCODING }];
  }
  return snapshot.encode.pending > 0
    ? [{ type: "normal", label: t("pauseEncoding"), action: TRAY_PAUSE_ENCODING }]
    : [];
}

export function buildTrayMenu(input: TrayMenuInput): TrayMenu {
  const connected = input.connection.state === "connected";
  const status = connectionRow(input.connection);
  const rows = connected ? attentionRows(input) : status ? [status] : [];
  const stats = connected ? statRows(input) : [];

  const separator: TrayMenuItem = { type: "separator" };
  const items: TrayMenuItem[] = [
    ...rows,
    ...(rows.length > 0 ? [separator] : []),
    ...stats,
    ...(stats.length > 0 ? [separator] : []),
    { type: "normal", label: t("open"), action: TRAY_OPEN },
    // These need the daemon, so don't promise them while there is none.
    { type: "normal", label: t("addStreamer"), action: TRAY_ADD_STREAMER, enabled: connected },
    ...(input.canOpenRecordings
      ? [{ type: "normal" as const, label: t("openRecordings"), action: TRAY_OPEN_RECORDINGS, enabled: connected }]
      : []),
    ...(connected ? encodingAction(input) : []),
    separator,
    { type: "normal", label: t("quit"), action: TRAY_QUIT },
  ];
  const attention = rows.filter(needsUser).length;
  return { items, attention, tooltip: tooltip(input, attention) };
}

function needsUser(item: TrayMenuItem): boolean {
  return (
    item.type === "normal" && (item.label.startsWith("⚠") || item.action === TRAY_INSTALL_UPDATE)
  );
}
