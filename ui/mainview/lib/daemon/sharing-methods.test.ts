import { describe, expect, test } from "bun:test"
import type { ShareExclusion, ShareVOD } from "@shared/types"
import { sharingMethods } from "./sharing-methods"

describe("getShareStatus", () => {
  test("collects every page of VODs", async () => {
    const all = Array.from({ length: 7 }, (_, i) => ({ dir: String(i) }) as ShareVOD)
    const asked: unknown[] = []
    const { getShareStatus } = sharingMethods(async (_subject, payload) => {
      asked.push(payload)
      const { vods, offset } = payload as { vods: boolean; offset: number }
      return vods ? { vods: all.slice(offset, offset + 3), vods_total: 7 } : {}
    })
    expect((await getShareStatus(true)).vods).toEqual(all)
    expect(asked.length).toBe(3)
    expect((await getShareStatus()).vods).toBeUndefined()
  })
})

describe("excludeFromSharing", () => {
  test("sends many exclusions in as few requests as fit", async () => {
    const sizes: number[] = []
    const { excludeFromSharing } = sharingMethods(async (subject, payload) => {
      expect(subject).toBe("share.exclude")
      sizes.push((payload as { exclusions: ShareExclusion[] }).exclusions.length)
      return {}
    })
    await excludeFromSharing(
      ...Array.from({ length: 4500 }, (_, i) => ({ kind: "vod" as const, session_id: String(i) })),
    )
    expect(sizes).toEqual([2000, 2000, 500])
  })
})
