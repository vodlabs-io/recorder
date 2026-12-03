import type { VOD } from "@/lib/daemon"

// Recordings can be HEVC: some platforms send their full quality only in it.
// HEVC plays in most players, but Windows' own players need Microsoft's HEVC
// Video Extensions, which not every PC has.

// The Microsoft Store page of Microsoft's HEVC Video Extensions.
export const HEVC_EXTENSIONS_URL = "https://apps.microsoft.com/detail/9NMZLZ57R3T7"

// hasHEVC reports whether any recording in the listing has HEVC video.
export function hasHEVC(sessions: VOD[]): boolean {
  return sessions.some((s) => s.files?.some((f) => f.video_codec === "hevc") ?? false)
}

// lacksHEVCPlayback reports whether this is Windows without HEVC decoding.
// In the desktop app the page runs in WebView2, which decodes HEVC with the
// same extension Windows' own players need.
export function lacksHEVCPlayback(
  userAgent = navigator.userAgent,
  canPlayType = (type: string) => document.createElement("video").canPlayType(type),
): boolean {
  return userAgent.includes("Windows") && canPlayType('video/mp4; codecs="hvc1.1.6.L120.90"') === ""
}
