import type { DownloadAllowance, DownloadJob, DownloadProgress } from "@shared/types"

// Wording and choices for the Downloads screen, shared with its tests.

// statusText names where a Download stands, as its badge shows it.
export function statusText(d: Pick<DownloadJob, "status" | "stage" | "reason">): string {
  switch (d.status) {
    case "queued":
      return "Queued"
    case "waiting":
      return "Waiting"
    case "downloading":
      return "Downloading"
    case "paused":
      return d.reason === "allowance" ? "Allowance used up" : d.reason === "disk" ? "Needs space" : "Paused"
    case "verifying":
      return d.stage === "import" ? "Importing" : d.stage === "move" ? "Moving" : "Checking"
    case "done":
      return "Done"
    case "failed":
      return "Failed"
    case "cancelled":
      return "Cancelled"
  }
}

// Why a Download waits, when the daemon didn't say more.
const WAITING: Record<string, string> = {
  sharer: "Nobody sharing this VOD is online right now.",
  cache: "Downloads are busy right now.",
  account: "VodLabs isn't taking downloads from this Recorder right now.",
  network: "VodLabs can't be reached right now.",
}

// Why a Download failed, when the daemon didn't say more.
const FAILED: Record<string, string> = {
  withdrawn: "This VOD is no longer shared.",
  not_found: "VodLabs no longer has this VOD.",
  files: "This VOD's files can't be downloaded.",
  verify: "The downloaded files kept failing their check.",
  import: "The files couldn't be put in the VOD Archive.",
  refused: "VodLabs refused this download.",
}

// sentence makes the daemon's words a sentence: a capital, and a full stop.
function sentence(s: string): string {
  const t = s.trim()
  if (!t) return t
  const capital = t.charAt(0).toUpperCase() + t.slice(1)
  return /[.!?]$/.test(capital) ? capital : `${capital}.`
}

// noteText is the line under a Download: what it waits for and when it tries
// again, why it failed, or a warning about where it went.
export function noteText(d: DownloadJob, now: Date = new Date()): string | null {
  const retry = d.resume_at ? retryText(new Date(d.resume_at), now) : ""
  switch (d.status) {
    case "waiting": {
      const why = sentence(d.error ?? "") || WAITING[d.reason ?? ""] || "Waiting to try again."
      return retry ? `${why} ${retry}` : why
    }
    case "paused": {
      if (d.reason === "allowance") {
        const at = d.resume_at ? ` It carries on ${whenText(new Date(d.resume_at), now)}.` : ""
        return `Today's download allowance is used up.${at}`
      }
      if (d.reason === "disk") {
        const why = sentence(d.error ?? "") || "There isn't enough free space in the Download folder."
        return retry ? `${why} ${retry}` : why
      }
      return null
    }
    case "failed":
      return sentence(d.error ?? "") || FAILED[d.reason ?? ""] || "The download failed."
    case "done":
      return d.warning ? sentence(d.warning) : null
  }
  return null
}

function retryText(at: Date, now: Date): string {
  if (at.getTime() <= now.getTime()) return "Trying again now."
  return `Trying again ${whenText(at, now)}.`
}

// whenText says when, near: "in 4 minutes", "at 18:30", "on Dec 2 at 01:00".
export function whenText(at: Date, now: Date = new Date()): string {
  const mins = Math.ceil((at.getTime() - now.getTime()) / 60_000)
  if (mins <= 1) return "in a minute"
  if (mins < 60) return `in ${mins} minutes`
  const time = at.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
  if (at.toDateString() === now.toDateString()) return `at ${time}`
  return `on ${at.toLocaleDateString([], { month: "short", day: "numeric" })} at ${time}`
}

// renewsText is when the day's allowance renews, as the end of its line, or
// nothing when that isn't known or has passed.
export function renewsText(a: Pick<DownloadAllowance, "resets_at">, now: Date = new Date()): string {
  if (!a.resets_at) return ""
  const at = new Date(a.resets_at)
  return at.getTime() > now.getTime() ? `, renews ${whenText(at, now)}` : ""
}

// downloadLabel names a Download's VOD: who, and the title or the day.
export function downloadLabel(
  d: Pick<DownloadJob, "display_name" | "username" | "title" | "started_at">,
): { who: string; what: string } {
  const who = d.display_name || d.username
  if (d.title) return { who, what: d.title }
  if (d.started_at) return { who, what: new Date(d.started_at).toLocaleString() }
  return { who, what: "" }
}

// progressOf is a Download's live progress, if it is running.
export function progressOf(id: number, progress: DownloadProgress[]): DownloadProgress | null {
  return progress.find((p) => p.id === id) ?? null
}

// percent is how far, 0 to 100.
export function percent(have: number, size: number): number {
  if (size <= 0) return 0
  return Math.min(100, Math.max(0, Math.floor((have * 100) / size)))
}

const MB = 1 << 20

// The speed limits offered, in bytes a second; 0 is none.
const RATES: { value: number; label: string }[] = [
  { value: 0, label: "No limit" },
  { value: 2 * MB, label: "2 MB/s" },
  { value: 5 * MB, label: "5 MB/s" },
  { value: 10 * MB, label: "10 MB/s" },
  { value: 25 * MB, label: "25 MB/s" },
  { value: 50 * MB, label: "50 MB/s" },
]

// rateOptions are the speed limits to choose from, with one set elsewhere
// (`vod downloads rate`) added so the choice shows.
export function rateOptions(rate: number): { choice: number; options: { value: number; label: string }[] } {
  if (RATES.some((r) => r.value === rate)) return { choice: rate, options: RATES }
  const label = `${Math.round((rate * 10) / MB) / 10} MB/s`
  return {
    choice: rate,
    options: [...RATES, { value: rate, label }].sort((a, b) => (a.value || Infinity) - (b.value || Infinity)),
  }
}

// ParseLink's rule, so the field can say at once that a paste isn't a link:
// the daemon has the last word.
export function looksLikeLink(s: string): boolean {
  const t = s.trim()
  return /^[0-9a-fA-F]{64}$/.test(t) || /[0-9a-fA-F]{64}/.test(t)
}
