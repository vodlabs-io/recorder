import type { Activity, StreamerView } from "@/lib/daemon"
import type { IndicatorState } from "@/components/ui/status-indicator"
import { i18n } from "@/i18n"

const t = i18n.getFixedT(null, "dashboard", "status")

export type StatusKey =
  | "blocked_no_space"
  | "recording"
  | "lagging"
  | "live_paused"
  | "processing"
  | "moving"
  | "restricted"
  | "live"
  | "disabled"
  | "monitoring"
  | "idle"
  | "unavailable"
  | "defunct"
  | "invalid"

// statusKey derives the single status a streamer displays, applying the same
// precedence the Status column shows: disabled, then live-status, then activity.
// "paused" is reserved for the streamer pausing their own live, which displays
// as Live Paused — distinct from the user disabling recording for them.
export function statusKey(s: StreamerView): StatusKey {
  // Monitor on, record off: seeing who is live is the whole point of that
  // pairing, so being live outranks the Disabled label.
  if (!s.record) {
    return s.monitor && s.liveStatus === "live" ? "live" : "disabled"
  }
  if (s.liveStatus === "invalid") return "invalid"
  if (s.liveStatus === "unavailable") return "unavailable"
  if (s.liveStatus === "defunct") return "defunct"
  if (s.liveStatus === "restricted" && !sessionActive(s)) return "restricted"
  switch (s.activity) {
    case "blocked_no_space":
      return "blocked_no_space"
    case "recording":
      return "recording"
    case "paused":
      return "live_paused"
    case "lagging":
      return "lagging"
    case "processing":
      return "processing"
    case "moving":
    case "moving_retrying":
      return "moving"
    case "monitoring":
      // Live lands before the session flips activity to recording; report it
      // rather than hold "Monitoring" through the gap.
      return s.liveStatus === "live" ? "live" : "monitoring"
    default:
      return "idle"
  }
}

// sessionActive reports whether a recording is in progress.
function sessionActive(s: StreamerView): boolean {
  return (
    s.activity === "recording" ||
    s.activity === "lagging" ||
    s.activity === "paused"
  )
}

// oneShotEligible reports whether a monitored streamer may be switched to
// record-once right now. It mirrors the daemon's rule, which is the one that
// counts (vlapi's monitorOffAllowed): a one-shot exists to capture the run
// happening now, so it needs recording on and the streamer live. Switching it
// on for anyone else deletes the streamer — the switch moves it out of the
// config into an entry that expires unless a recording starts.
export function oneShotEligible(s: StreamerView): boolean {
  if (!s.record) return false
  // An active session outranks the live status, which lags a stream that just
  // came back.
  if (s.activity === "recording" || s.activity === "lagging") return true
  return s.liveStatus === "live" || s.liveStatus === "paused"
}

// oneShotBlockedReason explains a locked Monitor switch, in the terms of what
// the user has to do to unlock it.
export function oneShotBlockedReason(s: StreamerView): string {
  return s.record ? t("oneShotOnlyLive") : t("oneShotEnableRecording")
}

// statusLabel names a status as the Status column shows it.
export function statusLabel(key: StatusKey): string {
  switch (key) {
    case "blocked_no_space":
      return t("label.blocked_no_space")
    case "recording":
      return t("label.recording")
    case "lagging":
      return t("label.lagging")
    case "live_paused":
      return t("label.live_paused")
    case "processing":
      return t("label.processing")
    case "moving":
      return t("label.moving")
    case "restricted":
      return t("label.restricted")
    case "live":
      return t("label.live")
    case "disabled":
      return t("label.disabled")
    case "monitoring":
      return t("label.monitoring")
    case "idle":
      return t("label.idle")
    case "unavailable":
      return t("label.unavailable")
    case "defunct":
      return t("label.defunct")
    case "invalid":
      return t("label.invalid")
  }
}

// STATUS_SORT_ORDER lists status keys from highest to lowest sort priority.
export const STATUS_SORT_ORDER: StatusKey[] = [
  // Sorted above everything: it is the only status that means footage is being
  // lost while you look at it.
  "blocked_no_space",
  "recording",
  "lagging",
  "live_paused",
  "processing",
  "moving",
  "live",
  "restricted",
  "disabled",
  "monitoring",
  "idle",
  "unavailable",
  "defunct",
  "invalid",
]

// isMoving reports whether a streamer has a finished recording on its way to the
// archive folder, retrying or not. Gates the Cancel move action.
export function isMoving(s: StreamerView): boolean {
  return s.activity === "moving" || s.activity === "moving_retrying"
}

// activityIndicator maps an activity to its tier and tooltip. Split out so the
// recording cards, which show only activity, tint their badges from the same
// mapping the row indicator uses.
export function activityIndicator(activity: Activity): {
  state: IndicatorState
  tooltip: string
} {
  switch (activity) {
    case "blocked_no_space":
      return {
        state: "error",
        tooltip: t("tooltip.noSpace"),
      }
    case "recording":
      return { state: "ok", tooltip: t("tooltip.recording") }
    case "monitoring":
      return { state: "info", tooltip: t("tooltip.monitoring") }
    case "processing":
      return { state: "info", tooltip: t("tooltip.processing") }
    case "moving":
      return { state: "info", tooltip: t("tooltip.moving") }
    case "lagging":
      return { state: "degraded", tooltip: t("tooltip.lagging") }
    case "paused":
      return { state: "degraded", tooltip: t("tooltip.paused") }
    case "moving_retrying":
      return { state: "degraded", tooltip: t("tooltip.movingRetrying") }
    case "interrupted":
      return {
        state: "degraded",
        tooltip: t("tooltip.interrupted"),
      }
    case "idle":
    default:
      return { state: "idle", tooltip: t("tooltip.idle") }
  }
}

// streamerIndicator maps a streamer to its status-indicator tier and an
// optional tooltip. Color carries severity, not activity type: green = works,
// blue = busy-and-normal, yellow = degraded, red glyph = fix your config,
// grey = intentionally inactive. "removed" gets no mapping — it's a transient
// teardown signal and the registry purges the streamer's KV moments later, so
// a row can only ever flash it (falls through to idle).
export function streamerIndicator(s: StreamerView): {
  state: IndicatorState
  pulse?: boolean
  tooltip?: string
} {
  if (!s.record) {
    // Live still reads as blue here — the label says Live, so a grey dot
    // beside it would contradict the row.
    if (s.monitor && s.liveStatus === "live") {
      return { state: "info", tooltip: t("tooltip.liveNotRecording") }
    }
    return { state: "idle", tooltip: t("tooltip.disabled") }
  }
  if (s.liveStatus === "invalid") {
    return { state: "error", tooltip: t("tooltip.invalid") }
  }
  if (s.liveStatus === "unavailable") {
    return { state: "degraded", pulse: false, tooltip: t("tooltip.unavailable") }
  }
  if (s.liveStatus === "defunct") {
    return { state: "idle", tooltip: t("tooltip.defunct") }
  }
  if (sessionActive(s)) return activityIndicator(s.activity)
  // Persistent degraded states: solid (no pulse) since nothing is actively
  // happening — they hold until a login/re-check clears them.
  if (s.liveStatus === "restricted") {
    return { state: "degraded", pulse: false, tooltip: t("tooltip.restricted") }
  }
  if (s.liveStatus === "auth_required") {
    return { state: "degraded", pulse: false, tooltip: t("tooltip.signIn") }
  }
  if (s.activity === "monitoring" && s.liveStatus === "live") {
    return { state: "info", tooltip: t("tooltip.live") }
  }
  return activityIndicator(s.activity)
}
