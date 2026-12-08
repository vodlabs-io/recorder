import type { ShareExclusion, ShareVOD, ShareVODState } from "@shared/types"

// Wording and choices for Sharing, shared by the Sharing screen and its tests.

// The words for why a VOD isn't shared. A reason this list doesn't know, such
// as the backend's own for refusing one, shows as it comes.
const REASONS: Record<string, string> = {
  platform: "vod.garden doesn't list this platform",
  access: "recorded behind a sign-in, paywall or age gate",
  adult: "the broadcast was marked adult",
  excluded: "you excluded it",
  no_manifest: "it has no vod.json, so its Streamer and times aren't known",
  not_ready: "it's still processing, moving or encoding",
  files: "a file is missing, or it has too many files",
  copy: "another folder holds the same files and is the one shared",
}

export function reasonText(reason: string | undefined): string {
  if (!reason) return "no reason given"
  return REASONS[reason] ?? reason.replace(/_/g, " ")
}

// stateText names where a VOD stands, as the list shows it.
export function stateText(state: ShareVODState): string {
  switch (state) {
    case "preparing":
      return "Preparing"
    case "sharing":
      return "Sending"
    case "pending":
      return "Being checked"
    case "listed":
      return "Shared"
    case "refused":
      return "Refused"
    case "withdrawn":
      return "Withdrawn"
    case "not_shared":
      return "Not shared"
  }
}

// isShared says whether a VOD is on its way to being shared or already is.
export function isShared(v: Pick<ShareVOD, "state">): boolean {
  return v.state === "listed" || v.state === "pending" || v.state === "sharing" || v.state === "preparing"
}

// blockedText explains the backend's reason for taking no shares.
export function blockedText(blocked: string | undefined): string | null {
  switch (blocked) {
    case undefined:
    case "":
      return null
    case "not_linked":
      return "This Recorder isn't signed in to a VodLabs account any more. Sign in again to share."
    case "not_enabled":
      return "Sharing is a closed test, and your account isn't in it yet. Nothing is shared until it is."
    case "sharing_suspended":
      return "Sharing is suspended for your account. Nothing from this Recorder is listed."
    default:
      return `The VodLabs service isn't taking shares from this Recorder (${blocked.replace(/_/g, " ")}).`
  }
}

// describeExclusion names an exclusion in words; vod names the VOD a session
// ID belongs to, when the list knows it.
export function describeExclusion(
  e: ShareExclusion,
  platformName: (p: string) => string,
  vod?: Pick<ShareVOD, "platform" | "username" | "start">,
): string {
  switch (e.kind) {
    case "platform":
      return `Everything from ${platformName(e.platform)}`
    case "streamer":
      return `${e.username} on ${platformName(e.platform)}`
    case "vod":
      if (vod) {
        const when = vod.start ? ` from ${new Date(vod.start).toLocaleDateString()}` : ""
        return `One VOD of ${vod.username} on ${platformName(vod.platform)}${when}`
      }
      return `One VOD (session ${e.session_id})`
  }
}

// sameExclusion says whether two exclusions name the same thing.
export function sameExclusion(a: ShareExclusion, b: ShareExclusion): boolean {
  if (a.kind !== b.kind) return false
  switch (a.kind) {
    case "platform":
      return a.platform === (b as typeof a).platform
    case "streamer":
      return a.platform === (b as typeof a).platform && a.username.toLowerCase() === (b as typeof a).username.toLowerCase()
    case "vod":
      return a.session_id === (b as typeof a).session_id
  }
}

// HASH_RATES are the hashing speeds the screen offers; 0 is the daemon's
// default (50 MB/s).
export const HASH_RATES: { value: number; label: string }[] = [
  { value: 10 << 20, label: "10 MB/s" },
  { value: 25 << 20, label: "25 MB/s" },
  { value: 0, label: "50 MB/s (default)" },
  { value: 100 << 20, label: "100 MB/s" },
  { value: 200 << 20, label: "200 MB/s" },
]

// hashRateOptions gives the choice to show for the daemon's rate, and the
// options with it: one set some other way (the CLI) is added as its own.
export function hashRateOptions(rate: number): { choice: number; options: { value: number; label: string }[] } {
  const choice = rate === 50 << 20 ? 0 : rate
  if (HASH_RATES.some((r) => r.value === choice)) return { choice, options: HASH_RATES }
  const label = `${Math.round(choice / (1 << 20))} MB/s`
  return { choice, options: [...HASH_RATES, { value: choice, label }].sort((a, b) => (a.value || 50 << 20) - (b.value || 50 << 20)) }
}

// UPLOAD_RATES are the upload speeds the screen offers, for pieces going up to
// the share cache when someone downloads a VOD this Recorder shares; 0 is the
// daemon's default (10 Mbit/s).
const MBIT = 125_000
export const UPLOAD_RATES: { value: number; label: string }[] = [
  { value: 2 * MBIT, label: "2 Mbit/s" },
  { value: 5 * MBIT, label: "5 Mbit/s" },
  { value: 0, label: "10 Mbit/s (default)" },
  { value: 25 * MBIT, label: "25 Mbit/s" },
  { value: 50 * MBIT, label: "50 Mbit/s" },
  { value: 100 * MBIT, label: "100 Mbit/s" },
]

// uploadRateOptions is hashRateOptions for the upload speed.
export function uploadRateOptions(rate: number): { choice: number; options: { value: number; label: string }[] } {
  const choice = rate === 10 * MBIT ? 0 : rate
  if (UPLOAD_RATES.some((r) => r.value === choice)) return { choice, options: UPLOAD_RATES }
  const label = `${Math.round((choice * 10) / MBIT) / 10} Mbit/s`
  return {
    choice,
    options: [...UPLOAD_RATES, { value: choice, label }].sort((a, b) => (a.value || 10 * MBIT) - (b.value || 10 * MBIT)),
  }
}
