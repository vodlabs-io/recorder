import { describe, expect, test } from "bun:test"
import type { DownloadJob } from "@shared/types"
import { looksLikeLink, noteText, percent, rateOptions, renewsText, statusText, whenText } from "./downloads"

const now = new Date("2026-12-01T12:00:00Z")

function job(over: Partial<DownloadJob>): DownloadJob {
  return {
    id: 1,
    vod: "a".repeat(64),
    platform: "twitch",
    username: "someone",
    size: 100,
    have: 0,
    position: 1,
    status: "queued",
    created_at: now.toISOString(),
    ...over,
  }
}

describe("statusText", () => {
  test("names each status, and a pause by its reason", () => {
    expect(statusText(job({ status: "paused", reason: "user" }))).toBe("Paused")
    expect(statusText(job({ status: "paused", reason: "allowance" }))).toBe("Allowance used up")
    expect(statusText(job({ status: "paused", reason: "disk" }))).toBe("Needs space")
    expect(statusText(job({ status: "verifying", stage: "import" }))).toBe("Importing")
    expect(statusText(job({ status: "verifying", stage: "verify" }))).toBe("Checking")
    expect(statusText(job({ status: "done" }))).toBe("Done")
  })
})

describe("noteText", () => {
  test("says what a Download waits for and when it tries again", () => {
    const at = new Date(now.getTime() + 2 * 60_000).toISOString()
    expect(noteText(job({ status: "waiting", reason: "sharer", resume_at: at }), now)).toBe(
      "Nobody sharing this VOD is online right now. Trying again in 2 minutes.",
    )
    expect(noteText(job({ status: "waiting", reason: "cache", error: "Busy", resume_at: at }), now)).toBe(
      "Busy. Trying again in 2 minutes.",
    )
  })

  test("says when the allowance renews", () => {
    const at = new Date(now.getTime() + 30 * 60_000).toISOString()
    expect(noteText(job({ status: "paused", reason: "allowance", resume_at: at }), now)).toBe(
      "Today's download allowance is used up. It carries on in 30 minutes.",
    )
  })

  test("words a failure the daemon didn't explain", () => {
    expect(noteText(job({ status: "failed", reason: "withdrawn" }), now)).toBe("This VOD is no longer shared.")
    expect(noteText(job({ status: "failed", reason: "verify", error: "the files kept failing" }), now)).toBe("The files kept failing.")
  })

  test("has nothing to say about a Download that's fine", () => {
    expect(noteText(job({ status: "downloading" }), now)).toBeNull()
    expect(noteText(job({ status: "paused", reason: "user" }), now)).toBeNull()
    expect(noteText(job({ status: "done" }), now)).toBeNull()
    expect(noteText(job({ status: "done", warning: "Kept in the Download folder" }), now)).toBe(
      "Kept in the Download folder.",
    )
  })
})

describe("whenText", () => {
  test("is near for near times", () => {
    expect(whenText(new Date(now.getTime() + 20_000), now)).toBe("in a minute")
    expect(whenText(new Date(now.getTime() + 45 * 60_000), now)).toBe("in 45 minutes")
  })
})

describe("renewsText", () => {
  test("says when the allowance renews, until it has", () => {
    const at = (ms: number) => new Date(now.getTime() + ms).toISOString()
    expect(renewsText({ resets_at: at(45 * 60_000) }, now)).toBe(", renews in 45 minutes")
    expect(renewsText({ resets_at: at(-60_000) }, now)).toBe("")
    expect(renewsText({}, now)).toBe("")
  })
})

describe("percent", () => {
  test("stays within 0 to 100", () => {
    expect(percent(50, 100)).toBe(50)
    expect(percent(5, 0)).toBe(0)
    expect(percent(200, 100)).toBe(100)
  })
})

describe("rateOptions", () => {
  test("offers the usual limits, and one set elsewhere", () => {
    expect(rateOptions(0).options[0]).toEqual({ value: 0, label: "No limit" })
    const odd = rateOptions(3 * (1 << 20))
    expect(odd.choice).toBe(3 * (1 << 20))
    expect(odd.options.map((o) => o.label)).toContain("3 MB/s")
    expect(odd.options[odd.options.length - 1]!.value).toBe(0)
  })
})

describe("looksLikeLink", () => {
  test("wants a Shared VOD's id somewhere in it", () => {
    const id = "ab".repeat(32)
    expect(looksLikeLink(id)).toBe(true)
    expect(looksLikeLink(`https://vod.garden/twitch/someone?shared=${id}`)).toBe(true)
    expect(looksLikeLink("https://vod.garden/twitch/someone")).toBe(false)
  })
})
