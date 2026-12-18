import { describe, expect, test } from "bun:test"
import type { Tag } from "@shared/types"
import {
  EMPTY_TAG_FILTER,
  checkTagName,
  effectiveTagFilter,
  indexTags,
  matchesTagFilter,
  matchesTagSearch,
  readTagFilter,
  removeFromTagFilter,
  renameInTagFilter,
  tagChipClasses,
  tagsOf,
} from "./tags"

const fps: Tag = { name: "FPS", color: "blue", streamers: [{ platform: "twitch", username: "shroud" }] }
const chatting: Tag = {
  name: "Just Chatting",
  streamers: [
    { platform: "twitch", username: "shroud" },
    { platform: "kick", username: "xqc" },
  ],
}
const tags = [fps, chatting]

describe("indexTags", () => {
  test("finds a Streamer's Tags whatever the case, sorted by name", () => {
    const index = indexTags(tags)
    expect(tagsOf(index, "Twitch", "Shroud").map((t) => t.name)).toEqual(["FPS", "Just Chatting"])
    expect(tagsOf(index, "kick", "xqc").map((t) => t.name)).toEqual(["Just Chatting"])
    expect(tagsOf(index, "twitch", "tenz")).toEqual([])
  })
})

describe("matchesTagFilter", () => {
  const shroud = [fps, chatting]
  const xqc = [chatting]
  const tenz: Tag[] = []

  test("no filter matches everything", () => {
    for (const row of [shroud, xqc, tenz]) expect(matchesTagFilter(row, EMPTY_TAG_FILTER)).toBe(true)
  })

  test("matches any of the selected Tags, ignoring case", () => {
    const f = { tags: ["fps", "Valorant"], untagged: false }
    expect(matchesTagFilter(shroud, f)).toBe(true)
    expect(matchesTagFilter(xqc, f)).toBe(false)
    expect(matchesTagFilter(tenz, f)).toBe(false)
  })

  test("Untagged matches only what carries none, alone or beside Tags", () => {
    expect(matchesTagFilter(tenz, { tags: [], untagged: true })).toBe(true)
    expect(matchesTagFilter(xqc, { tags: [], untagged: true })).toBe(false)
    const both = { tags: ["FPS"], untagged: true }
    expect(matchesTagFilter(tenz, both)).toBe(true)
    expect(matchesTagFilter(shroud, both)).toBe(true)
    expect(matchesTagFilter(xqc, both)).toBe(false)
  })
})

describe("matchesTagSearch", () => {
  test("matches a substring of a Tag's name", () => {
    expect(matchesTagSearch([chatting], "chat")).toBe(true)
    expect(matchesTagSearch([chatting], "fps")).toBe(false)
    expect(matchesTagSearch([chatting], "")).toBe(false)
  })
})

describe("remembered filters", () => {
  test("drop Tags that no longer exist and take the stored spelling", () => {
    const f = { tags: ["fps", "Gone", "just chatting"], untagged: true }
    expect(effectiveTagFilter(f, tags)).toEqual({ tags: ["FPS", "Just Chatting"], untagged: true })
  })

  test("are kept as they are when nothing changed", () => {
    const f = { tags: ["FPS"], untagged: false }
    expect(effectiveTagFilter(f, tags)).toBe(f)
  })

  test("follow a rename and a merge", () => {
    const f = { tags: ["FPS", "Chatting"], untagged: false }
    expect(renameInTagFilter(f, "fps", "Shooters")).toEqual({ tags: ["Shooters", "Chatting"], untagged: false })
    expect(renameInTagFilter(f, "Chatting", "FPS")).toEqual({ tags: ["FPS"], untagged: false })
    expect(renameInTagFilter(f, "Other", "X")).toBe(f)
  })

  test("drop a deleted Tag", () => {
    expect(removeFromTagFilter({ tags: ["FPS", "Chatting"], untagged: true }, "fps")).toEqual({
      tags: ["Chatting"],
      untagged: true,
    })
  })

  test("read back only in their own shape", () => {
    expect(readTagFilter(undefined)).toEqual(EMPTY_TAG_FILTER)
    expect(readTagFilter({ tags: ["A", 3], untagged: "yes" })).toEqual({ tags: ["A"], untagged: false })
  })
})

describe("checkTagName", () => {
  test("stores the name trimmed with inner whitespace collapsed", () => {
    expect(checkTagName("  Just   Chatting ")).toEqual({ name: "Just Chatting" })
    expect(checkTagName("🎮 Games")).toEqual({ name: "🎮 Games" })
  })

  test("refuses what the daemon refuses, in its words", () => {
    expect(checkTagName("   ")).toEqual({ error: "A tag needs a name." })
    expect(checkTagName("a, b")).toEqual({ error: "A tag name can't contain a comma." })
    expect(checkTagName("x".repeat(41))).toEqual({ error: "A tag name can be at most 40 characters." })
    expect(checkTagName("é".repeat(40))).toEqual({ name: "é".repeat(40) })
    expect(checkTagName("a\u0007b")).toEqual({ error: "A tag name can't contain control characters." })
  })
})

describe("tagChipClasses", () => {
  test("draws an unknown color gray", () => {
    expect(tagChipClasses("chartreuse")).toBe(tagChipClasses(undefined))
    expect(tagChipClasses("blue")).not.toBe(tagChipClasses(undefined))
  })
})
