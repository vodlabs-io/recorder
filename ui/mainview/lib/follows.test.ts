import { describe, expect, test } from "bun:test"
import type { FollowedAccount, FollowsResult } from "@shared/types"
import {
  EMPTY_FOLLOW_LIST,
  PAGES_AT_ONCE,
  addFollowsPage,
  arrangeFollows,
  followSorts,
  freeSlots,
  nextPicks,
  preselected,
  readFollows,
} from "./follows"

const accounts = (...names: string[]): FollowedAccount[] => names.map((username) => ({ username }))
const names = (list: FollowedAccount[]) => list.map((a) => a.username)

describe("freeSlots", () => {
  const limits = { streamers: 100, available: 60, network_used: 40 }
  test("is what the network leaves, less what is tracked", () => {
    expect(freeSlots(limits, 23)).toBe(37)
    expect(freeSlots(limits, 60)).toBe(0)
    expect(freeSlots(limits, 80)).toBe(0)
  })
  test("is unknown until the service has said", () => {
    expect(freeSlots(undefined, 3)).toBeNull()
    expect(freeSlots(null, 3)).toBeNull()
  })
})

describe("addFollowsPage", () => {
  test("lists an account once, live if any entry says so", () => {
    let list = addFollowsPage(EMPTY_FOLLOW_LIST, { accounts: accounts("a", "b"), skipped: 1 })
    list = addFollowsPage(list, { accounts: [{ username: "b", live: true }, { username: "c" }] })
    expect(list).toEqual({
      accounts: [{ username: "a" }, { username: "b", live: true }, { username: "c" }],
      skipped: 1,
    })
    expect(EMPTY_FOLLOW_LIST.accounts).toEqual([])
  })
})

describe("readFollows", () => {
  // A platform with one account on each of n pages.
  const pages = (n: number) => {
    const asked: (string | undefined)[] = []
    const read = async (page?: string): Promise<FollowsResult> => {
      asked.push(page)
      const i = Number(page ?? 0)
      return { ok: true, page: { accounts: accounts(`s${i}`), next: i + 1 < n ? String(i + 1) : undefined } }
    }
    return { asked, read }
  }

  test("reads to the end", async () => {
    const { asked, read } = pages(3)
    const got: string[] = []
    expect(await readFollows(read, undefined, (p) => (got.push(...names(p.accounts)), true))).toEqual({ state: "done" })
    expect(got).toEqual(["s0", "s1", "s2"])
    expect(asked).toEqual([undefined, "1", "2"])
  })

  test("pauses after its share of pages, and goes on from there", async () => {
    const { asked, read } = pages(PAGES_AT_ONCE + 2)
    expect(await readFollows(read, undefined, () => true)).toEqual({ state: "paused", next: String(PAGES_AT_ONCE) })
    expect(asked.length).toBe(PAGES_AT_ONCE)
    expect(await readFollows(read, String(PAGES_AT_ONCE), () => true)).toEqual({ state: "done" })
  })

  test("says where it failed, so that page can be asked for again", async () => {
    const { read } = pages(5)
    const failing = async (page?: string): Promise<FollowsResult> =>
      page === "2" ? { ok: false, code: "unavailable", message: "Try again." } : read(page)
    let n = 0
    expect(await readFollows(failing, undefined, () => (n++, true))).toEqual({
      state: "failed",
      next: "2",
      code: "unavailable",
      message: "Try again.",
    })
    expect(n).toBe(2)
    const broken = () => Promise.reject(new Error("timed out"))
    expect(await readFollows(broken, undefined, () => true)).toEqual({
      state: "failed",
      next: undefined,
      code: "",
      message: "timed out",
    })
  })

  test("stops when no one is waiting for it", async () => {
    const { asked, read } = pages(5)
    expect(await readFollows(read, undefined, () => false)).toBeNull()
    expect(asked.length).toBe(1)
  })
})

describe("followSorts", () => {
  test("offers who is live first only when someone is", () => {
    expect(followSorts(true)).toEqual(["live", "platform", "name"])
    expect(followSorts(false)).toEqual(["platform", "name"])
  })
})

describe("arrangeFollows", () => {
  const list: FollowedAccount[] = [
    { username: "zed", name: "Zed" },
    { username: "amy", name: "Émilie", live: true },
    { username: "bob" },
    { username: "cat", name: "Aki", live: true },
  ]
  const all = { query: "", liveOnly: false, sort: "live" as const }
  test("puts those on air first, each half in the platform's order", () => {
    expect(names(arrangeFollows(list, all))).toEqual(["amy", "cat", "zed", "bob"])
  })
  test("keeps the platform's order, or sorts by the name shown", () => {
    expect(names(arrangeFollows(list, { ...all, sort: "platform" }))).toEqual(["zed", "amy", "bob", "cat"])
    expect(names(arrangeFollows(list, { ...all, sort: "name" }))).toEqual(["cat", "bob", "amy", "zed"])
  })
  test("searches usernames and names, and narrows to those on air", () => {
    expect(names(arrangeFollows(list, { ...all, query: " ZE " }))).toEqual(["zed"])
    expect(names(arrangeFollows(list, { ...all, query: "aki" }))).toEqual(["cat"])
    expect(names(arrangeFollows(list, { ...all, liveOnly: true }))).toEqual(["amy", "cat"])
  })
  test("leaves the list it was given alone", () => {
    expect(names(list)).toEqual(["zed", "amy", "bob", "cat"])
  })
})

describe("nextPicks", () => {
  const shown = accounts("a", "b", "c", "d", "e")
  test("fills the slots that are left, in order", () => {
    expect(nextPicks(shown, new Set(), new Set(["b"]), 3)).toEqual(["a", "c", "d"])
    expect(nextPicks(shown, new Set(["c"]), new Set(["b"]), 3)).toEqual(["a", "d"])
    expect(nextPicks(shown, new Set(["a", "c", "d"]), new Set(["b"]), 3)).toEqual([])
  })
  test("takes everyone when the limit isn't known", () => {
    expect(nextPicks(shown, new Set(["a"]), new Set(), null)).toEqual(["b", "c", "d", "e"])
  })
})

describe("preselected", () => {
  const list = accounts("a", "b", "c")
  test("is everyone new when they all fit", () => {
    expect(preselected("twitch", list, new Set(["b"]), 2)).toEqual(["a", "c"])
  })
  test("is no one when they don't, or when it isn't known", () => {
    expect(preselected("twitch", list, new Set(), 2)).toEqual([])
    expect(preselected("twitch", list, new Set(), null)).toEqual([])
  })
  test("is no one where people follow more than streamers", () => {
    for (const p of ["tiktok", "instagram", "x", "youtube"]) {
      expect(preselected(p, list, new Set(), 100)).toEqual([])
    }
  })
})
