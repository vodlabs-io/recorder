import { describe, expect, test } from "bun:test"
import type { VOD } from "@/lib/daemon"
import { hasHEVC, lacksHEVCPlayback } from "./hevc"

function vod(...codecs: (string | undefined)[]): VOD {
  return {
    dir: "/v", root: "/", platform: "tiktok", username: "u", session_id: "s",
    total_bytes: 1, duration_sec: 1, state: "ready", from_manifest: true,
    files: codecs.map((video_codec, i) => ({ name: `vod${i}.mp4`, bytes: 1, has_thumb: false, video_codec })),
  } as VOD
}

describe("hasHEVC", () => {
  test("finds an HEVC file in any recording", () => {
    expect(hasHEVC([vod("h264"), vod("h264", "hevc")])).toBe(true)
  })
  test("ignores H.264 and unknown codecs, and recordings still processing", () => {
    expect(hasHEVC([vod("h264", undefined), { ...vod(), files: null }])).toBe(false)
  })
})

describe("lacksHEVCPlayback", () => {
  const windows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Edg/142.0"
  test("Windows that cannot decode HEVC", () => {
    expect(lacksHEVCPlayback(windows, () => "")).toBe(true)
  })
  test("Windows with the extension", () => {
    expect(lacksHEVCPlayback(windows, () => "probably")).toBe(false)
  })
  test("other systems are never asked", () => {
    expect(lacksHEVCPlayback("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", () => "")).toBe(false)
  })
})
