import { describe, expect, test } from "bun:test"
import {
  blockedText,
  describeExclusion,
  hashRateOptions,
  isShared,
  uploadRateOptions,
  reasonText,
  sameExclusion,
  stateText,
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

describe("isShared", () => {
  test("counts VODs on their way and listed", () => {
    expect(isShared({ state: "preparing" })).toBe(true)
    expect(isShared({ state: "sharing" })).toBe(true)
    expect(isShared({ state: "pending" })).toBe(true)
    expect(isShared({ state: "listed" })).toBe(true)
  })

  test("leaves out the rest", () => {
    expect(isShared({ state: "not_shared" })).toBe(false)
    expect(isShared({ state: "refused" })).toBe(false)
    expect(isShared({ state: "withdrawn" })).toBe(false)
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

  test("names a VOD by its Streamer when the list knows it", () => {
    const e = { kind: "vod" as const, session_id: "s1" }
    expect(describeExclusion(e, name)).toBe("One VOD (session s1)")
    expect(describeExclusion(e, name, { platform: "tiktok", username: "alice" })).toBe("One VOD of alice on Tiktok")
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
