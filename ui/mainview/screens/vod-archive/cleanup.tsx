import { useCallback, useEffect, useMemo, useState } from "react"
import { Link } from "react-router-dom"
import { Hourglass, Loader2, Lock, Star } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet"
import {
  getDaemonClient,
  type ProtectionRule,
  type RetentionDeletion,
  type RetentionForecast,
  type RetentionHistoryPage,
  type RetentionPreview,
  type VOD,
} from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { cn, formatBytes } from "@/lib/utils"
import { formatDue, formatClock, recordingsLabel, useRetentionStatus } from "@/state/retention"

// Words for each protection source, as a VOD's tooltip lists them.
export function protectionText(v: VOD): string {
  const src = v.protected_by ?? []
  if (src.length === 0) return ""
  const parts = src.map((s) => {
    switch (s) {
      case "vod":
        return "this recording"
      case "streamer":
        return `all of ${v.username || "this streamer"}'s recordings`
      case "platform":
        return `all ${platformDisplayName(v.platform)} recordings`
      case "favorite":
        return "a favorite"
    }
    return s
  })
  return `Protected from cleanup: ${parts.join(", ")}`
}

// FavoriteButton stars or unstars one VOD, optimistically.
export function FavoriteButton({
  session,
  onChanged,
  className,
}: {
  session: VOD
  onChanged?: (v: VOD, favorite: boolean) => void
  className?: string
}) {
  const [busy, setBusy] = useState(false)
  const fav = !!session.favorite
  const label = fav ? "Remove from favorites" : "Add to favorites"
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <Button
            size="icon-xs"
            variant="ghost"
            className={cn(fav ? "text-yellow-500" : "text-muted-foreground", className)}
            aria-label={label}
            aria-pressed={fav}
            disabled={busy}
            onClick={async (e) => {
              e.stopPropagation()
              setBusy(true)
              onChanged?.(session, !fav)
              try {
                await getDaemonClient().markVODs([session.dir], { favorite: !fav })
              } catch {
                onChanged?.(session, fav)
              } finally {
                setBusy(false)
              }
            }}
          >
            <Star className={cn("h-4 w-4", fav && "fill-current")} />
          </Button>
        }
      />
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

// MarkBadges shows a VOD's protection and its forecast on a card.
export function MarkBadges({
  session,
  due,
  lock = true,
}: {
  session: VOD
  due?: RetentionForecast
  // Whether to show the lock here; a card that shows it elsewhere passes false.
  lock?: boolean
}) {
  const prot = protectionText(session)
  return (
    <>
      {prot && lock && <ProtectionIcon session={session} />}
      {due && !prot && (
        <Tooltip>
          <TooltipTrigger
            render={
              <span className="inline-flex items-center gap-1 rounded-md border border-yellow-500/50 bg-yellow-500/10 px-1.5 py-0.5 text-xs font-normal text-yellow-700 dark:text-yellow-500">
                <Hourglass className="h-3 w-3" />
                Deletes {formatDue(due)}
              </span>
            }
          />
          <TooltipContent>{due.summary}</TooltipContent>
        </Tooltip>
      )}
    </>
  )
}

// ProtectionIcon is a lock with a tooltip naming what protects the VOD;
// nothing when nothing does.
export function ProtectionIcon({ session, className }: { session: VOD; className?: string }) {
  const prot = protectionText(session)
  if (!prot) return null
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span className={cn("inline-flex items-center text-muted-foreground", className)} aria-label={prot}>
            <Lock className="h-3.5 w-3.5" />
          </span>
        }
      />
      <TooltipContent>{prot}</TooltipContent>
    </Tooltip>
  )
}

// ProtectionSection is the info sheet's view of what protects a VOD, with a
// switch per level. Each switch changes only its own rule: switching off the
// streamer's leaves this recording's own protection as it was.
export function ProtectionSection({
  session,
  readOnly,
  due,
}: {
  session: VOD
  readOnly: boolean
  due?: RetentionForecast
}) {
  const status = useRetentionStatus()
  const [rules, setRules] = useState<ProtectionRule[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const src = new Set(session.protected_by ?? [])

  useEffect(() => {
    getDaemonClient().getProtectionRules().then(setRules).catch(() => {})
  }, [session.protected_by?.join(",")])

  const ruleFor = (scope: string) =>
    rules?.find(
      (r) =>
        r.scope === scope &&
        r.platform === session.platform &&
        (scope === "platform" || r.username === session.username),
    )

  const toggle = async (fn: () => Promise<unknown>) => {
    setBusy(true)
    setError(null)
    try {
      await fn()
      setRules(await getDaemonClient().getProtectionRules())
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  if (!status) return null
  if (readOnly) {
    return <p className="text-sm text-muted-foreground">Never deleted by cleanup: it is in a read-only folder.</p>
  }
  const streamerRule = ruleFor("streamer")
  const platformRule = ruleFor("platform")
  return (
    <div className="space-y-2 text-sm">
      <Level
        label="This recording"
        checked={src.has("vod")}
        disabled={busy}
        onChange={(on) => toggle(() => getDaemonClient().markVODs([session.dir], { protected: on }))}
      />
      {session.platform && session.username && (
        <Level
          label={`All of ${session.username}'s recordings`}
          detail={streamerRule ? recordingsLabel(streamerRule.vods) : undefined}
          checked={src.has("streamer")}
          disabled={busy}
          onChange={(on) =>
            toggle(() =>
              getDaemonClient().setProtectionRule({
                scope: "streamer",
                platform: session.platform,
                username: session.username,
                protected: on,
              }),
            )
          }
        />
      )}
      {session.platform && (
        <Level
          label={`All ${platformDisplayName(session.platform)} recordings`}
          detail={platformRule ? recordingsLabel(platformRule.vods) : undefined}
          checked={src.has("platform")}
          disabled={busy}
          onChange={(on) =>
            toggle(() =>
              getDaemonClient().setProtectionRule({
                scope: "platform",
                platform: session.platform,
                protected: on,
              }),
            )
          }
        />
      )}
      {src.has("favorite") && (
        <p className="text-muted-foreground">Also kept as a favorite, while "Never delete favorites" is on.</p>
      )}
      {!src.size && due && (
        <p className="text-yellow-700 dark:text-yellow-500">
          Cleanup deletes it {formatDue(due)}: {due.summary.toLowerCase()}.
        </p>
      )}
      {!status.active && (
        <p className="text-muted-foreground">
          Automatic cleanup is off.{" "}
          <Link className="underline underline-offset-2" to="/settings/cleanup">
            Set it up
          </Link>
        </p>
      )}
      {error && <p className="text-destructive">{error}</p>}
    </div>
  )
}

function Level({
  label,
  detail,
  checked,
  disabled,
  onChange,
}: {
  label: string
  detail?: string
  checked: boolean
  disabled: boolean
  onChange: (on: boolean) => void
}) {
  return (
    <label className="flex items-center gap-2">
      <Switch size="sm" checked={checked} disabled={disabled} onCheckedChange={(v) => onChange(v === true)} />
      <span>{label}</span>
      {detail && <span className="text-muted-foreground">· {detail}</span>}
    </label>
  )
}

// CleanupLine is the VOD Archive's one-line summary of cleanup.
export function CleanupLine({ onHistory }: { onHistory: () => void }) {
  const status = useRetentionStatus()
  if (!status) return null
  const free = status.disks
    .filter((d) => d.known)
    .reduce((min, d) => (min === null || d.free_bytes < min ? d.free_bytes : min), null as number | null)
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground">
      <span className="tabular-nums">
        {recordingsLabel(status.vods)} · {formatBytes(status.bytes)}
        {free !== null && <> · {formatBytes(free)} free</>}
        {status.protected.vods > 0 && <> · {status.protected.vods.toLocaleString()} protected</>}
      </span>
      <span aria-hidden>·</span>
      {status.paused ? (
        <Link className="text-yellow-700 underline underline-offset-2 dark:text-yellow-500" to="/settings/cleanup">
          Cleanup paused · Review
        </Link>
      ) : status.active ? (
        <span>
          Cleanup on
          {status.next_run_at && <>, next {formatClock(status.next_run_at)}</>}
          {status.last_run && status.last_run.freed_bytes > 0 && (
            <>, last freed {formatBytes(status.last_run.freed_bytes)}</>
          )}
          {status.running && (
            <>
              {" "}
              · <Loader2 className="inline h-3 w-3 animate-spin" /> deleting {status.running.done} of{" "}
              {status.running.total}
            </>
          )}
        </span>
      ) : (
        <Link className="underline underline-offset-2" to="/settings/cleanup">
          Cleanup is off · Set up
        </Link>
      )}
      <span aria-hidden>·</span>
      <button className="underline underline-offset-2" onClick={onHistory}>
        History
      </button>
    </div>
  )
}

// PreviewListDialog lists the recordings a preview deletes.
export function PreviewListDialog({
  preview,
  open,
  onOpenChange,
}: {
  preview: RetentionPreview | null
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {preview ? `${recordingsLabel(preview.vods)} would be deleted` : "Nothing to show"}
          </DialogTitle>
          <DialogDescription>
            {preview ? `${formatBytes(preview.bytes)} in all, oldest first.` : ""}
          </DialogDescription>
        </DialogHeader>
        <div className="max-h-[60vh] overflow-y-auto">
          <table className="w-full text-sm">
            <tbody>
              {(preview?.items ?? []).map((it) => (
                <tr key={it.dir} className="border-b last:border-0">
                  <td className="py-1.5 pr-3 whitespace-nowrap tabular-nums text-muted-foreground">
                    {it.start ? new Date(it.start).toLocaleDateString() : "—"}
                  </td>
                  <td className="py-1.5 pr-3">
                    <div className="font-medium">{it.display_name || it.username || "Unknown streamer"}</div>
                    <div className="text-xs text-muted-foreground">
                      {platformDisplayName(it.platform)}
                      {it.title && <> · {it.title}</>}
                    </div>
                  </td>
                  <td className="py-1.5 pr-3 whitespace-nowrap tabular-nums">{formatBytes(it.bytes)}</td>
                  <td className="py-1.5 text-xs text-muted-foreground">{it.summary}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {preview?.truncated && (
            <p className="pt-2 text-xs text-muted-foreground">
              …and {(preview.vods - preview.items.length).toLocaleString()} more.
            </p>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

const HISTORY_PAGE = 100

// CleanupHistorySheet lists every recording the recorder deleted, by cleanup
// or by hand, and the ones it found removed outside it.
export function CleanupHistorySheet({
  open,
  onOpenChange,
  initialStreamer = "",
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  initialStreamer?: string
}) {
  const [filter, setFilter] = useState(initialStreamer)
  const [page, setPage] = useState<RetentionHistoryPage | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const status = useRetentionStatus()

  useEffect(() => {
    if (open) setFilter(initialStreamer)
  }, [open, initialStreamer])

  const load = useCallback(
    async (offset: number) => {
      setLoading(true)
      setError(null)
      try {
        const res = await getDaemonClient().getRetentionHistory({
          offset,
          limit: HISTORY_PAGE,
          username: filter.trim() || undefined,
        })
        setPage((p) =>
          offset === 0 || !p ? res : { ...res, deletions: [...p.deletions, ...res.deletions], runs: [...p.runs, ...res.runs] },
        )
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e))
      } finally {
        setLoading(false)
      }
    },
    [filter],
  )

  useEffect(() => {
    if (!open) return
    const t = setTimeout(() => void load(0), 200)
    return () => clearTimeout(t)
  }, [open, load, status?.last_run?.id])

  const runs = useMemo(() => new Map((page?.runs ?? []).map((r) => [r.id, r])), [page])
  const groups = useMemo(() => groupByDay(page?.deletions ?? []), [page])

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="data-[side=right]:sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>Cleanup history</SheetTitle>
          <SheetDescription>
            Every recording deleted in the last 180 days, by cleanup or by you, and why.
          </SheetDescription>
        </SheetHeader>
        <div className="flex flex-col gap-3 overflow-y-auto px-4 pb-4">
          <Input
            placeholder="Filter by streamer username…"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          {error && <p className="text-destructive">{error}</p>}
          {page && page.deletions.length === 0 && !loading && (
            <p className="text-muted-foreground">
              Nothing deleted yet. Recordings you or cleanup delete are listed here for 180 days.
            </p>
          )}
          {groups.map(([day, rows]) => (
            <section key={day} className="flex flex-col gap-1">
              <h3 className="text-xs font-medium tracking-wide text-muted-foreground/80 uppercase">{day}</h3>
              {rows.map((d) => (
                <HistoryRow key={d.id} d={d} run={d.run_id ? runs.get(d.run_id) : undefined} />
              ))}
            </section>
          ))}
          {page && page.deletions.length < page.total && (
            <Button variant="outline" size="sm" disabled={loading} onClick={() => void load(page.deletions.length)}>
              {loading && <Loader2 className="h-4 w-4 animate-spin" />}
              Show more
            </Button>
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}

function groupByDay(rows: RetentionDeletion[]): [string, RetentionDeletion[]][] {
  const out: [string, RetentionDeletion[]][] = []
  for (const d of rows) {
    const day = new Date(d.updated_at).toLocaleDateString([], {
      weekday: "short",
      month: "short",
      day: "numeric",
      year: "numeric",
    })
    const last = out[out.length - 1]
    if (last && last[0] === day) last[1].push(d)
    else out.push([day, [d]])
  }
  return out
}

function HistoryRow({ d, run }: { d: RetentionDeletion; run?: { trigger: string } }) {
  const failed = d.state === "failed"
  return (
    <div className="rounded-md border px-3 py-2">
      <div className="flex items-baseline gap-2">
        <span className="font-medium">{d.display_name || d.username || "Unknown streamer"}</span>
        <span className="text-xs text-muted-foreground">{platformDisplayName(d.platform)}</span>
        <span className="ml-auto text-xs tabular-nums text-muted-foreground">
          {new Date(d.updated_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
        </span>
      </div>
      <div className="text-xs text-muted-foreground">
        {d.start ? `Recorded ${new Date(d.start).toLocaleDateString()}` : "Recording date unknown"}
        {d.title && <> · {d.title}</>} · {formatBytes(d.bytes)}
      </div>
      <div className={cn("text-xs", failed ? "text-destructive" : "")}>
        {failed ? `Not deleted: ${d.error}` : d.summary}
        {run && d.cause !== "manual" && <span className="text-muted-foreground"> · {triggerLabel(run.trigger)}</span>}
      </div>
      <div className="truncate font-mono text-[11px] text-muted-foreground/80" title={d.dir}>
        {d.dir}
      </div>
    </div>
  )
}

function triggerLabel(t: string): string {
  switch (t) {
    case "schedule":
      return "scheduled cleanup"
    case "low_space":
      return "cleanup after low disk space"
    case "archive_grew":
      return "cleanup after new recordings"
    case "policy":
      return "when you saved the policy"
    case "manual":
      return "when you chose Clean up now"
    case "resume":
      return "when you resumed cleanup"
  }
  return t
}

// DeletedHint tells someone searching for a streamer that cleanup deleted
// some of their recordings recently, and where to see which.
export function DeletedHint({ username, onHistory }: { username: string; onHistory: () => void }) {
  const [n, setN] = useState(0)
  const status = useRetentionStatus()
  useEffect(() => {
    const u = username.trim()
    if (!u || !status) {
      setN(0)
      return
    }
    const t = setTimeout(() => {
      getDaemonClient()
        .getRetentionHistory({
          username: u,
          limit: 1,
          since: Math.floor(Date.now() / 1000) - 30 * 86400,
        })
        .then((p) => setN(p.total))
        .catch(() => setN(0))
    }, 300)
    return () => clearTimeout(t)
  }, [username, status?.last_run?.id, status != null])
  if (n === 0) return null
  return (
    <p className="text-sm text-muted-foreground">
      {recordingsLabel(n)} of {username.trim()} {n === 1 ? "was" : "were"} deleted in the last 30 days.{" "}
      <button className="underline underline-offset-2" onClick={onHistory}>
        See why
      </button>
    </p>
  )
}
