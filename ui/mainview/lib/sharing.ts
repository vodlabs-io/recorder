import type { ShareExclusion, ShareStatus, ShareVOD, ShareVODState, VOD } from "@shared/types"

// Wording and choices for Sharing, shared by the Sharing screen and the VOD
// Archive.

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

// The same reasons as a filter's choices name them.
const REASON_LABELS: Record<string, string> = {
  platform: "Platform not listed",
  access: "Signed in, paid or age-gated",
  adult: "Marked adult",
  excluded: "Excluded by you",
  no_manifest: "No vod.json",
  files: "Files missing or too many",
  copy: "Copy of another folder",
}

export function reasonLabel(reason: string): string {
  const words = REASON_LABELS[reason] ?? reason.replace(/_/g, " ")
  return words.charAt(0).toUpperCase() + words.slice(1)
}

// stateText names where a VOD stands.
export function stateText(state: ShareState): string {
  switch (state) {
    case "waiting":
      return "Waiting for the next check"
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

// ShareState is where a VOD stands, as the app shows it: what the daemon's
// last look said, or waiting for its next one after an exclusion was removed.
export type ShareState = ShareVODState | "waiting"

// ShareScope is what one exclusion covers.
export type ShareScope = ShareExclusion["kind"]

// ShareInfo is one VOD's standing with Sharing.
export type ShareInfo = {
  state: ShareState
  reason?: string
  // The user's exclusions that keep it out.
  excluded: ShareScope[]
}

type SharedVOD = Pick<VOD, "dir" | "platform" | "username" | "session_id">

// scopeExclusion is the exclusion that covers a VOD at one scope, or null when
// the VOD doesn't name what that scope needs.
export function scopeExclusion(v: SharedVOD, scope: ShareScope): ShareExclusion | null {
  switch (scope) {
    case "vod":
      return v.session_id ? { kind: "vod", session_id: v.session_id } : null
    case "streamer":
      return v.platform && v.username ? { kind: "streamer", platform: v.platform, username: v.username } : null
    case "platform":
      return v.platform ? { kind: "platform", platform: v.platform } : null
  }
}

const SCOPES: ShareScope[] = ["vod", "streamer", "platform"]

// shareInfos gives each VOD's standing by its folder. An exclusion counts as
// soon as it is made, before the daemon has looked at the VODs again. A VOD
// the daemon hasn't looked at, such as one still processing, has none.
export function shareInfos(
  vods: readonly SharedVOD[],
  status: Pick<ShareStatus, "vods" | "exclusions">,
): Map<string, ShareInfo> {
  const reported = new Map((status.vods ?? []).map((v) => [v.dir, v]))
  const rules = new Set(status.exclusions.map(exclusionKey))
  const out = new Map<string, ShareInfo>()
  for (const v of vods) {
    const r = reported.get(v.dir)
    if (!r) continue
    const excluded = SCOPES.filter((scope) => {
      const e = scopeExclusion(v, scope)
      return e !== null && rules.has(exclusionKey(e))
    })
    if (excluded.length > 0 && r.reason !== "no_manifest") {
      out.set(v.dir, { state: "not_shared", reason: "excluded", excluded })
    } else if (excluded.length === 0 && r.reason === "excluded") {
      out.set(v.dir, { state: "waiting", excluded })
    } else {
      out.set(v.dir, { state: r.state, reason: r.reason, excluded })
    }
  }
  return out
}

// ShareGroup sorts the states into what a user looks for.
export type ShareGroup = "shared" | "progress" | "not_shared"

export const GROUP_LABELS: Record<ShareGroup, string> = {
  shared: "Shared",
  progress: "In progress",
  not_shared: "Not shared",
}

export function shareGroup(state: ShareState): ShareGroup {
  switch (state) {
    case "listed":
      return "shared"
    case "waiting":
    case "preparing":
    case "sharing":
    case "pending":
      return "progress"
    case "not_shared":
    case "refused":
    case "withdrawn":
      return "not_shared"
  }
}

// canShare says whether the VOD is shared, or would be but for the user's own
// exclusions.
export function canShare(info: ShareInfo): boolean {
  return info.reason === "excluded" || shareGroup(info.state) !== "not_shared"
}

// ShareFilter narrows the VOD Archive by standing: a group, or one reason for
// not being shared, as "not_shared:<reason>".
export type ShareFilter = "all" | ShareGroup | `not_shared:${string}`

// A VOD that isn't shared and comes without a reason.
const NO_REASON = "other"

export function parseShareFilter(s: string | null): ShareFilter | null {
  if (s === "all" || s === "shared" || s === "progress" || s === "not_shared") return s
  return s?.startsWith("not_shared:") ? (s as ShareFilter) : null
}

export function matchesShareFilter(info: ShareInfo | undefined, filter: ShareFilter): boolean {
  if (filter === "all") return true
  if (!info) return false
  const group = shareGroup(info.state)
  return filter === group || filter === `${group}:${info.reason || NO_REASON}`
}

// shareFilterLabel names a filter for its button, which says what it filters
// by until something is picked.
export function shareFilterLabel(filter: ShareFilter): string {
  if (filter === "all") return "Sharing"
  if (filter in GROUP_LABELS) return GROUP_LABELS[filter as ShareGroup]
  return reasonLabel(filter.slice("not_shared:".length))
}

// countShares counts VODs by group, and those not shared by reason, the most
// common first.
export function countShares(infos: Iterable<ShareInfo>): {
  groups: Record<ShareGroup, number>
  reasons: { reason: string; count: number }[]
} {
  const groups = { shared: 0, progress: 0, not_shared: 0 }
  const reasons = new Map<string, number>()
  for (const info of infos) {
    const group = shareGroup(info.state)
    groups[group]++
    if (group !== "not_shared") continue
    const reason = info.reason || NO_REASON
    reasons.set(reason, (reasons.get(reason) ?? 0) + 1)
  }
  return {
    groups,
    reasons: [...reasons]
      .map(([reason, count]) => ({ reason, count }))
      .sort((a, b) => b.count - a.count || a.reason.localeCompare(b.reason)),
  }
}

// shareSentence says where a VOD stands, in full.
export function shareSentence(info: ShareInfo | undefined): string {
  if (!info) return "Not checked yet."
  if (shareGroup(info.state) === "not_shared") {
    return `${stateText(info.state)}: ${reasonText(info.reason)}.`
  }
  return info.state === "listed" ? "Shared on vod.garden." : `${stateText(info.state)}.`
}

// bulkShareNote says what sharing several VODs again didn't do: some are kept
// out by a wider exclusion, and some can't be shared at all.
export function bulkShareNote(infos: (ShareInfo | undefined)[]): string | null {
  const wider = infos.filter((i) => i?.excluded.some((s) => s !== "vod")).length
  const cant = infos.filter((i) => i && !canShare(i)).length
  const notes: string[] = []
  if (wider > 0) {
    notes.push(`${wider} of them ${wider === 1 ? "is" : "are"} still kept out with their whole streamer or platform.`)
  }
  if (cant > 0) notes.push(`${cant} of them can't be shared; Info on a VOD says why.`)
  return notes.length > 0 ? notes.join(" ") : null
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

// describeExclusion names an exclusion in words.
export function describeExclusion(e: ShareExclusion, platformName: (p: string) => string): string {
  switch (e.kind) {
    case "platform":
      return `Everything from ${platformName(e.platform)}`
    case "streamer":
      return `${e.username} on ${platformName(e.platform)}`
    case "vod":
      return `One VOD (session ${e.session_id})`
  }
}

function exclusionKey(e: ShareExclusion): string {
  switch (e.kind) {
    case "platform":
      return `platform\n${e.platform.toLowerCase()}`
    case "streamer":
      return `streamer\n${e.platform.toLowerCase()}\n${e.username.toLowerCase()}`
    case "vod":
      return `vod\n${e.session_id}`
  }
}

// sameExclusion says whether two exclusions name the same thing.
export function sameExclusion(a: ShareExclusion, b: ShareExclusion): boolean {
  return exclusionKey(a) === exclusionKey(b)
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
