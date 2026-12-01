import { useCallback, useEffect, useRef, useState } from "react"
import { appStore } from "@/state/app-state"
import { getDaemonClient } from "@/lib/daemon"
import type { ShareStatus } from "@shared/types"

// SHARING_OPEN shows sign-in and Sharing to everyone. While Sharing is a
// closed test it stays false: the account menu and the Sharing screen appear
// only on a Recorder that is already signed in (`vod cloud login`), and every
// other Recorder looks as it did.
export const SHARING_OPEN = false

// useCloudAccount is this Recorder's VodLabs account link, as the daemon last
// published it; null until it has.
export function useCloudAccount() {
  return appStore((s) => s.daemon.cloudLinkStatus)
}

// useSharingVisible says whether to show the account menu and Sharing.
export function useSharingVisible(): boolean {
  const linked = appStore((s) => s.daemon.cloudLinkStatus?.linked ?? false)
  return SHARING_OPEN || linked
}

const POLL_MS = 5_000

// useShareStatus polls share.status while the screen that asked is open, with
// every VOD when vods is set. refresh() asks again at once, and apply() takes
// the status a change answered with.
export function useShareStatus(vods: boolean) {
  const [status, setStatus] = useState<ShareStatus | null>(null)
  const [error, setError] = useState<string | null>(null)
  const alive = useRef(true)

  const refresh = useCallback(async () => {
    try {
      const st = await getDaemonClient().getShareStatus(vods)
      if (!alive.current) return
      setStatus(st)
      setError(null)
    } catch (err) {
      if (!alive.current) return
      setError(err instanceof Error ? err.message : String(err))
    }
  }, [vods])

  useEffect(() => {
    alive.current = true
    void refresh()
    const timer = setInterval(() => {
      if (document.visibilityState === "visible") void refresh()
    }, POLL_MS)
    return () => {
      alive.current = false
      clearInterval(timer)
    }
  }, [refresh])

  // A change answers with Sharing at a glance but without the VODs, so keep
  // the list from the last poll until the next one.
  const apply = useCallback((st: ShareStatus) => {
    setStatus((prev) => ({ ...st, vods: st.vods ?? prev?.vods }))
    setError(null)
  }, [])

  return { status, error, refresh, apply }
}
