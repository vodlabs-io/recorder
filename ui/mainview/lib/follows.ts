import type { FollowedAccount, FollowsPage, FollowsResult, ServiceLimits } from "@shared/types"

// What the import of followed accounts shows and picks, apart from how it draws.

// PAGES_AT_ONCE is how many pages are read before asking whether to go on.
export const PAGES_AT_ONCE = 25

// Platforms people mostly follow for more than live streams, so most of a list
// there would never be recorded.
const MOSTLY_NOT_STREAMERS = new Set(["tiktok", "instagram", "x", "youtube"])

// freeSlots is how many more streamers this recorder may track, or null while
// the service hasn't said. Every streamer listed counts, the ones the service
// has no room for included: they are first in line.
export function freeSlots(limits: ServiceLimits | null | undefined, tracked: number): number | null {
  return limits ? Math.max(0, limits.available - tracked) : null
}

// FollowList is what has been read of a list so far.
export type FollowList = {
  accounts: FollowedAccount[]
  skipped: number
}

export const EMPTY_FOLLOW_LIST: FollowList = { accounts: [], skipped: 0 }

// addFollowsPage adds a page to the list. An account that comes up again keeps
// its place, and is live if either entry says so.
export function addFollowsPage(list: FollowList, page: FollowsPage): FollowList {
  const at = new Map(list.accounts.map((a, i) => [a.username, i]))
  const accounts = [...list.accounts]
  for (const a of page.accounts) {
    const i = at.get(a.username)
    if (i === undefined) {
      at.set(a.username, accounts.length)
      accounts.push(a)
    } else if (a.live && !accounts[i].live) {
      accounts[i] = { ...accounts[i], live: true }
    }
  }
  return { accounts, skipped: list.skipped + (page.skipped ?? 0) }
}

// ReadEnd is how reading ended: at the end of the list, after PAGES_AT_ONCE
// pages, or at a page that couldn't be read. next is where to go on from.
export type ReadEnd =
  | { state: "done" }
  | { state: "paused"; next: string }
  | { state: "failed"; next?: string; code: string; message: string }

// readFollows reads pages one after the other, starting with from (the first
// when undefined), handing each to onPage. It stops, answering null, once
// onPage returns false.
export async function readFollows(
  read: (page?: string) => Promise<FollowsResult>,
  from: string | undefined,
  onPage: (page: FollowsPage) => boolean,
): Promise<ReadEnd | null> {
  let next = from
  for (let i = 0; i < PAGES_AT_ONCE; i++) {
    let res: FollowsResult
    try {
      res = await read(next)
    } catch (e) {
      res = { ok: false, code: "", message: e instanceof Error ? e.message : String(e) }
    }
    if (!res.ok) {
      return { state: "failed", next, code: res.code, message: res.message }
    }
    if (!onPage(res.page)) return null
    if (!res.page.next) return { state: "done" }
    next = res.page.next
  }
  return { state: "paused", next: next! }
}

export type FollowSort = "live" | "platform" | "name"

// followSorts is what a list can be sorted by, its usual order first. Not every
// platform says who is live, and only a list with someone live has a use for
// that order.
export function followSorts(anyLive: boolean): FollowSort[] {
  return anyLive ? ["live", "platform", "name"] : ["platform", "name"]
}

// arrangeFollows filters and sorts the accounts for the list. "platform" keeps
// the platform's order, and so does "live" within each half.
export function arrangeFollows(
  accounts: FollowedAccount[],
  { query, liveOnly, sort }: { query: string; liveOnly: boolean; sort: FollowSort },
): FollowedAccount[] {
  const q = query.trim().toLowerCase()
  const shown = accounts.filter(
    (a) =>
      (!liveOnly || a.live) &&
      (q === "" || a.username.includes(q) || (a.name ?? "").toLowerCase().includes(q)),
  )
  if (sort === "platform") return shown
  return shown.sort((a, b) =>
    sort === "live"
      ? Number(b.live ?? false) - Number(a.live ?? false)
      : (a.name || a.username).localeCompare(b.name || b.username),
  )
}

// nextPicks is what "Select first N" adds: the first of the shown accounts not
// picked or tracked yet, as many as there are slots for.
export function nextPicks(
  shown: FollowedAccount[],
  picked: ReadonlySet<string>,
  tracked: ReadonlySet<string>,
  free: number | null,
): string[] {
  const open = shown.filter((a) => !picked.has(a.username) && !tracked.has(a.username))
  const room = free === null ? open.length : Math.max(0, free - picked.size)
  return open.slice(0, room).map((a) => a.username)
}

// preselected is what starts out picked once the whole list is read: everyone
// not tracked yet, if they all fit. Otherwise no one, so that nobody's slots go
// to whoever happens to be first.
export function preselected(
  platform: string,
  accounts: FollowedAccount[],
  tracked: ReadonlySet<string>,
  free: number | null,
): string[] {
  if (free === null || MOSTLY_NOT_STREAMERS.has(platform)) return []
  const open = accounts.filter((a) => !tracked.has(a.username))
  return open.length <= free ? open.map((a) => a.username) : []
}
