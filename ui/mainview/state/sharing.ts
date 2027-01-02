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

// useShareStatus polls share.status while the screen that asked is open. With
// vods it also holds every VOD's standing, which it asks for again only when
// the daemon has looked at them since. refresh() asks at once, and apply()
// takes the status a change answered with. Nothing is asked while on is false.
export function useShareStatus(vods: boolean, on = true) {
  const [status, setStatus] = useState<ShareStatus | null>(null)
  const [error, setError] = useState<string | null>(null)
  const alive = useRef(true)
  // Bumped by every poll and every change: an answer to an older question
  // than the last one is dropped.
  const asked = useRef(0)
  // The glance the VODs held now were listed with.
  const listed = useRef<string | null>(null)
  const polling = useRef(false)

  const refresh = useCallback(async () => {
    const turn = ++asked.current
    try {
      const client = getDaemonClient()
      const glance = await client.getShareStatus()
      const key = listKey(glance)
      const st = vods && key !== listed.current ? await client.getShareStatus(true) : glance
      if (!alive.current || turn !== asked.current) return
      if (st.vods) listed.current = key
      setStatus((prev) => keepUnchanged(prev, st))
      setError(null)
    } catch (err) {
      if (!alive.current || turn !== asked.current) return
      setError(err instanceof Error ? err.message : String(err))
    }
  }, [vods])

  useEffect(() => {
    if (!on) {
      listed.current = null
      setStatus(null)
      setError(null)
      return
    }
    alive.current = true
    void refresh()
    const timer = setInterval(() => {
      if (document.visibilityState !== "visible" || polling.current) return
      polling.current = true
      void refresh().finally(() => {
        polling.current = false
      })
    }, POLL_MS)
    return () => {
      alive.current = false
      clearInterval(timer)
    }
  }, [refresh, on])

  const apply = useCallback((st: ShareStatus) => {
    asked.current++
    setStatus((prev) => keepUnchanged(prev, st))
    setError(null)
  }, [])

  return { status, error, refresh, apply }
}

// listKey changes whenever the daemon has a new list of VODs.
function listKey(st: ShareStatus): string {
  return JSON.stringify([st.enabled, st.linked, st.last_pass, st.counts])
}

// keepUnchanged carries over what a new status leaves out (the VODs) or
// repeats, so that only what changed looks new to a screen.
function keepUnchanged(prev: ShareStatus | null, next: ShareStatus): ShareStatus {
  if (!prev) return next
  const exclusions = same(prev.exclusions, next.exclusions) ? prev.exclusions : next.exclusions
  const merged = { ...next, exclusions, vods: next.vods ?? prev.vods, vods_total: undefined }
  const { vods: a, ...was } = prev
  const { vods: b, ...is } = merged
  return a === b && same(was, is) ? prev : merged
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b)
}
