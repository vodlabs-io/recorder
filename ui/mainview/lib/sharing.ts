import type { ShareExclusion, ShareVOD, ShareVODState } from "@shared/types"
import { i18n } from "@/i18n"
import { formatDate, formatSpeed } from "@/i18n/format"

const t = i18n.getFixedT(null, "sharing")

// Wording and choices for Sharing, shared by the Sharing screen and its tests.

// The words for why a VOD isn't shared. A reason this list doesn't know, such
// as the backend's own for refusing one, shows as it comes.
export function reasonText(reason: string | undefined): string {
  switch (reason) {
    case undefined:
    case "":
      return t("reason.none")
    case "platform":
      return t("reason.platform")
    case "access":
      return t("reason.access")
    case "adult":
      return t("reason.adult")
    case "excluded":
      return t("reason.excluded")
    case "no_manifest":
      return t("reason.no_manifest", { file: "vod.json" })
    case "not_ready":
      return t("reason.not_ready")
    case "files":
      return t("reason.files")
    case "copy":
      return t("reason.copy")
  }
  return reason.replace(/_/g, " ")
}

// stateText names where a VOD stands, as the list shows it.
export function stateText(state: ShareVODState): string {
  switch (state) {
    case "preparing":
      return t("state.preparing")
    case "sharing":
      return t("state.sharing")
    case "pending":
      return t("state.pending")
    case "listed":
      return t("state.listed")
    case "refused":
      return t("state.refused")
    case "withdrawn":
      return t("state.withdrawn")
    case "not_shared":
      return t("state.not_shared")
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
      return t("blocked.not_linked")
    case "not_enabled":
      return t("blocked.not_enabled")
    case "sharing_suspended":
      return t("blocked.sharing_suspended")
    default:
      return t("blocked.other", { reason: blocked.replace(/_/g, " ") })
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
      return t("exclusion.platform", { platform: platformName(e.platform) })
    case "streamer":
      return t("exclusion.streamer", { name: e.username, platform: platformName(e.platform) })
    case "vod":
      if (vod) {
        const name = vod.username
        const platform = platformName(vod.platform)
        return vod.start
          ? t("exclusion.vodDated", { name, platform, date: formatDate(vod.start, "date") })
          : t("exclusion.vod", { name, platform })
      }
      return t("exclusion.session", { id: e.session_id })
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
const HASH_RATES = [10 << 20, 25 << 20, 0, 100 << 20, 200 << 20]
const DEFAULT_HASH_RATE = 50 << 20

function hashRateLabel(value: number): string {
  return value === 0 ? t("hashRateDefault", { rate: formatSpeed(DEFAULT_HASH_RATE) }) : formatSpeed(value)
}

// hashRateOptions gives the choice to show for the daemon's rate, and the
// options with it: one set some other way (the CLI) is added as its own.
export function hashRateOptions(rate: number): { choice: number; options: { value: number; label: string }[] } {
  const choice = rate === DEFAULT_HASH_RATE ? 0 : rate
  const values = HASH_RATES.includes(choice)
    ? HASH_RATES
    : [...HASH_RATES, choice].sort((a, b) => (a || DEFAULT_HASH_RATE) - (b || DEFAULT_HASH_RATE))
  return { choice, options: values.map((value) => ({ value, label: hashRateLabel(value) })) }
}
