import { describe, expect, test } from "bun:test"
import type { ShareVOD, ShareVODState } from "@shared/types"
import {
  blockedText,
  bulkShareNote,
  countShares,
  describeExclusion,
  hashRateOptions,
  matchesShareFilter,
  parseShareFilter,
  reasonText,
  sameExclusion,
  shareFilterLabel,
  shareGroup,
  shareInfos,
  type ShareInfo,
  shareSentence,
  stateText,
  uploadRateOptions,
} from "./sharing"

const name = (p: string) => p.charAt(0).toUpperCase() + p.slice(1)

describe("reasonText", () => {
  test("words every reason the Recorder gives", () => {
    for (const r of ["platform", "access", "adult", "excluded", "no_manifest", "not_ready", "files", "copy"]) {
      expect(reasonText(r)).not.toBe(r)
    }
  })

  test("shows a reason it doesn't know as it comes", () => {
    expect(reasonText("too_short")).toBe("too short")
    expect(reasonText(undefined)).toBe("no reason given")
  })
})

describe("stateText", () => {
  test("names each state", () => {
    expect(stateText("listed")).toBe("Shared")
    expect(stateText("pending")).toBe("Being checked")
    expect(stateText("not_shared")).toBe("Not shared")
  })
})

const vod = (dir: string, over = {}) => ({
  dir,
  platform: "twitch",
  username: "alice",
  session_id: `s-${dir}`,
  ...over,
})
const listedVOD = (dir: string, state: ShareVODState, reason?: string): ShareVOD => ({
  ...vod(dir),
  size: 1,
  state,
  reason,
})

describe("shareInfos", () => {
  test("gives what the daemon reported, by folder", () => {
    const infos = shareInfos([vod("a"), vod("b"), vod("new")], {
      vods: [listedVOD("a", "listed"), listedVOD("b", "refused", "access")],
      exclusions: [],
    })
    expect(infos.get("a")).toEqual({ state: "listed", reason: undefined, excluded: [] })
    expect(infos.get("b")).toEqual({ state: "refused", reason: "access", excluded: [] })
    expect(infos.has("new")).toBe(false)
  })

  test("counts an exclusion before the daemon looks again", () => {
    const vods = [listedVOD("a", "listed"), listedVOD("b", "listed")]
    const infos = shareInfos([vod("a"), vod("b")], { vods, exclusions: [{ kind: "vod", session_id: "s-a" }] })
    expect(infos.get("a")).toEqual({ state: "not_shared", reason: "excluded", excluded: ["vod"] })
    expect(infos.get("b")?.state).toBe("listed")
  })

  test("names every exclusion that covers a VOD, whatever the case", () => {
    const infos = shareInfos([vod("a", { username: "Alice" })], {
      vods: [listedVOD("a", "listed")],
      exclusions: [
        { kind: "platform", platform: "twitch" },
        { kind: "streamer", platform: "twitch", username: "alice" },
        { kind: "streamer", platform: "kick", username: "alice" },
      ],
    })
    expect(infos.get("a")?.excluded).toEqual(["streamer", "platform"])
  })

  test("waits for the next look once the exclusion is gone", () => {
    const infos = shareInfos([vod("a")], { vods: [listedVOD("a", "not_shared", "excluded")], exclusions: [] })
    expect(infos.get("a")).toEqual({ state: "waiting", excluded: [] })
    expect(shareGroup("waiting")).toBe("progress")
  })
})

describe("share filter", () => {
  const info = (state: ShareInfo["state"], reason?: string): ShareInfo => ({ state, reason, excluded: [] })

  test("matches a group or one reason", () => {
    expect(matchesShareFilter(info("listed"), "shared")).toBe(true)
    expect(matchesShareFilter(info("pending"), "shared")).toBe(false)
    expect(matchesShareFilter(info("pending"), "progress")).toBe(true)
    expect(matchesShareFilter(info("refused", "access"), "not_shared")).toBe(true)
    expect(matchesShareFilter(info("refused", "access"), "not_shared:access")).toBe(true)
    expect(matchesShareFilter(info("refused", "access"), "not_shared:platform")).toBe(false)
    expect(matchesShareFilter(info("withdrawn"), "not_shared:other")).toBe(true)
  })

  test("leaves out VODs that haven't been looked at, unless it shows all", () => {
    expect(matchesShareFilter(undefined, "all")).toBe(true)
    expect(matchesShareFilter(undefined, "not_shared")).toBe(false)
  })

  test("reads only filters it knows", () => {
    expect(parseShareFilter("shared")).toBe("shared")
    expect(parseShareFilter("not_shared:access")).toBe("not_shared:access")
    expect(parseShareFilter("nope")).toBeNull()
    expect(parseShareFilter(null)).toBeNull()
  })

  test("counts groups, and reasons with the most common first", () => {
    const { groups, reasons } = countShares([
      info("listed"),
      info("preparing"),
      info("not_shared", "platform"),
      info("refused", "access"),
      info("not_shared", "access"),
      info("withdrawn"),
    ])
    expect(groups).toEqual({ shared: 1, progress: 1, not_shared: 4 })
    expect(reasons).toEqual([
      { reason: "access", count: 2 },
      { reason: "other", count: 1 },
      { reason: "platform", count: 1 },
    ])
  })

  test("names itself", () => {
    expect(shareFilterLabel("progress")).toBe("In progress")
    expect(shareFilterLabel("not_shared:adult")).toBe("Marked adult")
    expect(shareFilterLabel("all")).toBe("Sharing")
  })
})

describe("shareSentence", () => {
  test("says where a VOD stands and why", () => {
    expect(shareSentence({ state: "listed", excluded: [] })).toBe("Shared on vod.garden.")
    expect(shareSentence({ state: "not_shared", reason: "excluded", excluded: ["vod"] })).toBe(
      "Not shared: you excluded it.",
    )
    expect(shareSentence(undefined)).toBe("Not checked yet.")
  })
})

describe("bulkShareNote", () => {
  test("says nothing when every VOD can be shared", () => {
    expect(bulkShareNote([{ state: "waiting", excluded: [] }, undefined])).toBeNull()
  })

  test("counts what stays out", () => {
    const note = bulkShareNote([
      { state: "not_shared", reason: "excluded", excluded: ["vod", "streamer"] },
      { state: "refused", reason: "access", excluded: [] },
      { state: "refused", reason: "access", excluded: [] },
    ])
    expect(note).toContain("1 of them is still kept out")
    expect(note).toContain("2 of them can't be shared")
  })
})

describe("blockedText", () => {
  test("says nothing when nothing blocks", () => {
    expect(blockedText(undefined)).toBeNull()
    expect(blockedText("")).toBeNull()
  })

  test("explains the closed test", () => {
    expect(blockedText("not_enabled")).toContain("closed test")
  })

  test("still says something for a reason it doesn't know", () => {
    expect(blockedText("over_quota")).toContain("over quota")
  })
})

describe("describeExclusion", () => {
  test("names a platform and a Streamer", () => {
    expect(describeExclusion({ kind: "platform", platform: "twitch" }, name)).toBe("Everything from Twitch")
    expect(describeExclusion({ kind: "streamer", platform: "tiktok", username: "alice" }, name)).toBe(
      "alice on Tiktok",
    )
  })
})

describe("sameExclusion", () => {
  test("matches a Streamer whatever the case of the name", () => {
    expect(
      sameExclusion(
        { kind: "streamer", platform: "tiktok", username: "Alice" },
        { kind: "streamer", platform: "tiktok", username: "alice" },
      ),
    ).toBe(true)
  })

  test("tells kinds and names apart", () => {
    expect(sameExclusion({ kind: "platform", platform: "tiktok" }, { kind: "platform", platform: "twitch" })).toBe(false)
    expect(
      sameExclusion({ kind: "platform", platform: "tiktok" }, { kind: "streamer", platform: "tiktok", username: "a" }),
    ).toBe(false)
    expect(sameExclusion({ kind: "vod", session_id: "a" }, { kind: "vod", session_id: "a" })).toBe(true)
  })
})

describe("hashRateOptions", () => {
  test("shows the daemon's default as the default choice", () => {
    expect(hashRateOptions(50 << 20).choice).toBe(0)
  })

  test("picks a listed rate", () => {
    const { choice, options } = hashRateOptions(25 << 20)
    expect(choice).toBe(25 << 20)
    expect(options.some((o) => o.value === 25 << 20)).toBe(true)
  })

  test("adds a rate set some other way, in order", () => {
    const { choice, options } = hashRateOptions(75 << 20)
    expect(choice).toBe(75 << 20)
    const values = options.map((o) => o.value || 50 << 20)
    expect(values).toEqual([...values].sort((a, b) => a - b))
    expect(options.find((o) => o.value === 75 << 20)?.label).toBe("75 MB/s")
  })
})

describe("uploadRateOptions", () => {
  test("shows the daemon's default as the default choice", () => {
    expect(uploadRateOptions(1_250_000).choice).toBe(0)
  })

  test("adds a rate set some other way, in order", () => {
    const { choice, options } = uploadRateOptions(3_000_000)
    expect(choice).toBe(3_000_000)
    const i = options.findIndex((o) => o.value === 3_000_000)
    expect(options[i].label).toBe("24 Mbit/s")
    expect(options[i - 1].value).toBe(0)
    expect(options[i + 1].value).toBe(25 * 125_000)
  })
})
