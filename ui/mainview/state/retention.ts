import { useEffect, useSyncExternalStore } from "react"
import { appStore } from "@/state/app-state"
import {
  getDaemonClient,
  type RetentionForecast,
  type RetentionPolicy,
  type RetentionStatus,
} from "@/lib/daemon"

// Cleanup's live status, from the daemon.retention KV key. Null on a daemon
// without cleanup, which is how the UI tells a daemon too old for it.
export function useRetentionStatus(): RetentionStatus | null {
  return appStore((s) => s.daemon.retention)
}

// The forecast (what cleanup deletes within a week) is fetched, not pushed:
// it is re-pulled whenever the status says it changed. Module scope, because
// the VOD Archive's cards and tab both read it.
let forecast = new Map<string, RetentionForecast>()
let forecastRev = ""
let inflight = ""
const listeners = new Set<() => void>()

function emit() {
  for (const cb of listeners) cb()
}

function loadForecast(rev: string) {
  if (rev === forecastRev || rev === inflight) return
  inflight = rev
  getDaemonClient()
    .getRetentionForecast(7)
    .then((list) => {
      forecast = new Map(list.map((f) => [f.dir, f]))
      forecastRev = rev
      emit()
    })
    .catch(() => {})
    .finally(() => {
      if (inflight === rev) inflight = ""
    })
}

// useForecast returns the VODs cleanup will delete within a week, by folder.
export function useForecast(): Map<string, RetentionForecast> {
  const status = useRetentionStatus()
  const active = status?.active ?? false
  const rev = status?.forecast_rev ?? ""
  useEffect(() => {
    if (!active) {
      if (forecast.size > 0) {
        forecast = new Map()
        forecastRev = ""
        emit()
      }
      return
    }
    if (rev) loadForecast(rev)
  }, [active, rev])
  return useSyncExternalStore(
    (cb) => {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    () => forecast,
  )
}

// Sizes in the cleanup settings are whole GB as the app shows them (GiB), and
// written with an explicit GiB so the daemon reads the same number back.
export function parseGB(v: string): number | null {
  const m = /^\s*([\d.]+)\s*([KMGT]i?B?)?\s*$/i.exec(v ?? "")
  if (!m) return null
  const n = Number.parseFloat(m[1])
  if (!Number.isFinite(n)) return null
  const unit = (m[2] ?? "GiB").toUpperCase()
  const si = !unit.includes("I") && unit.length > 1
  const pow = { K: 1, M: 2, G: 3, T: 4 }[unit[0] as "K" | "M" | "G" | "T"] ?? 3
  const bytes = n * Math.pow(si ? 1000 : 1024, pow)
  return Math.round((bytes / 1024 ** 3) * 10) / 10
}

export function gbToPolicy(gb: number): string {
  return `${Math.round(gb * 10) / 10}GiB`
}

// Ages are whole days in the settings; the daemon also takes hours and weeks.
export function parseDays(v: string): number | null {
  const m = /^\s*([\d.]+)\s*([hdw])?\s*$/i.exec(v ?? "")
  if (!m) return null
  const n = Number.parseFloat(m[1])
  switch ((m[2] ?? "d").toLowerCase()) {
    case "h":
      return Math.round((n / 24) * 10) / 10
    case "w":
      return n * 7
  }
  return n
}

export function daysToPolicy(days: number): string {
  return Number.isInteger(days) ? `${days}d` : `${Math.round(days * 24)}h`
}

// describePolicy says in words what a policy deletes.
export function describePolicy(p: RetentionPolicy): string {
  const parts: string[] = []
  const age = parseDays(p.max_age)
  if (p.max_age && age) parts.push(`older than ${age} day${age === 1 ? "" : "s"}`)
  const size = parseGB(p.max_storage)
  if (p.max_storage && size) parts.push(`beyond ${size} GB in all`)
  const free = parseGB(p.min_free_space)
  if (p.min_free_space && free) parts.push(`when a disk has under ${free} GB free`)
  if (parts.length === 0) return "No limits set"
  return `Deletes recordings ${parts.join(", ")}`
}

export function recordingsLabel(n: number): string {
  return `${n.toLocaleString()} recording${n === 1 ? "" : "s"}`
}

// formatDue renders when a forecast says a VOD goes.
export function formatDue(f: RetentionForecast, now = Date.now()): string {
  if (f.due_now) return "at the next cleanup"
  const ms = new Date(f.at).getTime() - now
  const days = ms / 86_400_000
  const prefix = f.estimate ? "in about " : "in "
  if (days < 1) {
    const h = Math.max(1, Math.round(ms / 3_600_000))
    return `${prefix}${h} hour${h === 1 ? "" : "s"}`
  }
  const d = Math.round(days)
  return `${prefix}${d} day${d === 1 ? "" : "s"}`
}

export function formatClock(iso?: string): string {
  if (!iso) return ""
  const d = new Date(iso)
  if (isNaN(d.getTime())) return ""
  const sameDay = new Date().toDateString() === d.toDateString()
  return sameDay
    ? d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : d.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })
}
