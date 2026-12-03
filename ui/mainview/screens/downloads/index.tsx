import { useCallback, useEffect, useState } from "react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Progress } from "@/components/ui/progress"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Banner } from "@/components/banner"
import { ConnectionBanner } from "@/components/connection-banner"
import { appStore } from "@/state/app-state"
import {
  getDaemonClient,
  type DownloadAllowance,
  type DownloadJob,
  type DownloadProgress,
} from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { formatBytes, formatSpeed } from "@/lib/utils"
import { canPlayDownloads, playDownload } from "@/lib/play-vod"
import {
  downloadLabel,
  looksLikeLink,
  noteText,
  percent,
  progressOf,
  rateOptions,
  statusText,
  whenText,
} from "@/lib/downloads"
import {
  ChevronsUp,
  Download,
  FolderOpen,
  Loader2,
  MonitorPlay,
  Pause,
  Play,
  RotateCcw,
  Trash2,
  X,
} from "lucide-react"

// The Downloads screen is the Download queue: Shared VODs fetched from
// VodLabs into this Recorder's VOD Archive. The list re-pulls whenever
// snapshot.downloads.queueRev moves; running Downloads' progress streams via
// snapshot.downloads.progress. Everything here goes to this machine's daemon
// only.

function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e)
}

function formatEta(sec: number): string {
  if (sec <= 0) return ""
  if (sec < 60) return `${sec}s`
  const m = Math.floor(sec / 60)
  if (m < 60) return `${m}m`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

function StatusBadge({ d }: { d: DownloadJob }) {
  const text = statusText(d)
  switch (d.status) {
    case "downloading":
    case "verifying":
      return (
        <Badge variant="secondary" className="font-normal">
          <Loader2 className="mr-1 h-3 w-3 animate-spin" />
          {text}
        </Badge>
      )
    case "failed":
      return (
        <Badge variant="destructive" className="font-normal">
          {text}
        </Badge>
      )
    case "done":
      return (
        <Badge variant="secondary" className="font-normal">
          {text}
        </Badge>
      )
    default:
      return (
        <Badge variant="outline" className="font-normal">
          {text}
        </Badge>
      )
  }
}

// RunningProgress is a running Download's bar: bytes, speed and time left
// while downloading; how far the check has got while checking.
function RunningProgress({ d, progress }: { d: DownloadJob; progress: DownloadProgress | null }) {
  const have = progress?.have ?? d.have
  const size = progress?.size || d.size
  const value = percent(have, size)
  const detail = (() => {
    if (progress?.stage === "verify") return `Checking the files… ${value}%`
    if (progress?.stage === "import") return "Putting the VOD in the Archive…"
    if (progress?.stage === "move") return "Copying to the Archive folder…"
    const bits = [`${formatBytes(have)} of ${formatBytes(size)}`]
    if (progress?.speed) bits.push(formatSpeed(progress.speed))
    if (progress?.eta_sec) bits.push(`${formatEta(progress.eta_sec)} left`)
    if (progress && progress.sources > 0) {
      bits.push(progress.sources === 1 ? "1 sharer online" : `${progress.sources} sharers online`)
    }
    return bits.join(" • ")
  })()
  const indeterminate = progress?.stage === "import" || progress?.stage === "move"
  return (
    <div className="flex flex-col gap-1">
      <Progress value={indeterminate ? null : value} />
      <span className="text-xs text-muted-foreground">{detail}</span>
    </div>
  )
}

function AllowanceLine({ allowance }: { allowance: DownloadAllowance }) {
  if (allowance.allowance_bytes <= 0) return null
  const left = Math.max(allowance.remaining_bytes, 0)
  return (
    <p className="text-xs text-muted-foreground">
      Today's allowance: {formatBytes(left)} of {formatBytes(allowance.allowance_bytes)} left
      {allowance.resets_at ? `, renews ${whenText(new Date(allowance.resets_at))}` : ""}.
    </p>
  )
}

export default function Downloads() {
  const connected = appStore((s) => s.connection.state === "connected")
  const live = appStore((s) => s.downloads)
  const client = getDaemonClient()

  const [downloads, setDownloads] = useState<DownloadJob[] | null>(null)
  const [paused, setPaused] = useState(false)
  const [rate, setRate] = useState(0)
  const [allowance, setAllowance] = useState<DownloadAllowance | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [link, setLink] = useState("")
  const [adding, setAdding] = useState(false)
  const [addError, setAddError] = useState<string | null>(null)
  // Row-level action in flight; disables that row's buttons.
  const [busyId, setBusyId] = useState<number | null>(null)

  const refresh = useCallback(async () => {
    try {
      const q = await getDaemonClient().listDownloads()
      setDownloads(q.downloads)
      setPaused(q.paused)
      setRate(q.rate)
      setAllowance(q.allowance ?? null)
      setError(null)
    } catch (e) {
      setError(errorText(e))
    }
  }, [])

  // Re-pull on connect and whenever the queue's rev marker moves.
  useEffect(() => {
    if (connected) void refresh()
  }, [connected, live.queueRev, refresh])

  const act = useCallback(
    async (id: number, fn: () => Promise<void>) => {
      setBusyId(id)
      try {
        await fn()
        await refresh()
      } catch (e) {
        setError(errorText(e))
      } finally {
        setBusyId(null)
      }
    },
    [refresh],
  )

  const add = useCallback(async () => {
    const value = link.trim()
    if (!value) return
    if (!looksLikeLink(value)) {
      setAddError("Paste a vod.garden link to a shared VOD.")
      return
    }
    setAdding(true)
    setAddError(null)
    try {
      await getDaemonClient().enqueueDownload(value)
      setLink("")
      await refresh()
    } catch (e) {
      setAddError(errorText(e))
    } finally {
      setAdding(false)
    }
  }, [link, refresh])

  const togglePaused = useCallback(async () => {
    try {
      await getDaemonClient().setDownloadsPaused(!paused)
      await refresh()
    } catch (e) {
      setError(errorText(e))
    }
  }, [paused, refresh])

  const changeRate = useCallback(
    async (r: number) => {
      try {
        await getDaemonClient().setDownloadRate(r)
        await refresh()
      } catch (e) {
        setError(errorText(e))
      }
    },
    [refresh],
  )

  const rates = rateOptions(rate)
  const firstQueued = (downloads ?? []).find((d) => d.status === "queued")?.id
  const canOpen = client.capabilities.openPath
  const canWatch = canPlayDownloads()

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-medium">Downloads</h2>
          <Select
            value={String(rates.choice)}
            disabled={!connected || downloads === null}
            onValueChange={(v) => {
              if (v == null) return
              void changeRate(Number(v))
            }}
          >
            <SelectTrigger className="ml-auto h-8 w-36" title="Download speed limit">
              <SelectValue>
                {(value: string | null) => rates.options.find((o) => String(o.value) === value)?.label ?? value}
              </SelectValue>
            </SelectTrigger>
            <SelectContent>
              {rates.options.map((o) => (
                <SelectItem key={o.value} value={String(o.value)}>
                  {o.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            variant="outline"
            size="sm"
            className="h-8"
            onClick={() => void togglePaused()}
            disabled={!connected || downloads === null}
          >
            {paused ? <Play className="h-4 w-4" /> : <Pause className="h-4 w-4" />}
            {paused ? "Resume all" : "Pause all"}
          </Button>
        </div>

        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            void add()
          }}
        >
          <Input
            className="h-9"
            placeholder="Paste a vod.garden link to a shared VOD"
            value={link}
            disabled={!connected || adding}
            onChange={(e) => {
              setLink(e.target.value)
              setAddError(null)
            }}
          />
          <Button type="submit" size="sm" className="h-9" disabled={!connected || adding || !link.trim()}>
            {adding ? <Loader2 className="h-4 w-4 animate-spin" /> : <Download className="h-4 w-4" />}
            Download
          </Button>
        </form>
        {addError && <p className="-mt-2 text-sm text-destructive">{addError}</p>}

        {allowance && <AllowanceLine allowance={allowance} />}

        {paused && (
          <Banner icon={Pause}>
            Downloads are paused. They carry on from where they stopped when you resume.
          </Banner>
        )}

        {error && <p className="text-sm text-destructive">{error}</p>}

        {!connected ? (
          <p className="text-sm text-muted-foreground">Daemon not connected.</p>
        ) : downloads === null ? (
          <p className="text-sm text-muted-foreground">Loading downloads…</p>
        ) : downloads.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No downloads. On vod.garden, choose "Download with Recorder" on a shared VOD and paste the link
            here. Downloaded VODs go in your VOD Archive like your own recordings.
          </p>
        ) : (
          <div className="flex flex-col gap-2">
            {downloads.map((d) => {
              const busy = busyId === d.id
              const { who, what } = downloadLabel(d)
              const note = noteText(d)
              const running = d.status === "downloading" || d.status === "verifying"
              const active = running || d.status === "queued" || d.status === "waiting" || d.status === "paused"
              return (
                <Card key={d.id} className="py-0">
                  <CardContent className="flex flex-col gap-2 p-3">
                    <div className="flex items-center gap-2">
                      <span className="shrink-0 truncate text-sm font-medium">
                        {platformDisplayName(d.platform)} / {who}
                      </span>
                      <span className="truncate text-xs text-muted-foreground">
                        {what}
                        {what ? " • " : ""}
                        {formatBytes(d.size)}
                      </span>
                      <span className="ml-auto flex shrink-0 items-center gap-1">
                        <StatusBadge d={d} />

                        {d.status === "done" && d.dir && canOpen && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Open folder"
                            onClick={() => void client.openPath(d.dir!)}
                          >
                            <FolderOpen className="h-4 w-4" />
                          </Button>
                        )}
                        {d.status === "queued" && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Download next"
                            disabled={busy || d.id === firstQueued}
                            onClick={() => void act(d.id, () => client.reorderDownload(d.id, "top"))}
                          >
                            <ChevronsUp className="h-4 w-4" />
                          </Button>
                        )}
                        {d.status === "downloading" && canWatch && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Watch while it downloads"
                            onClick={() => playDownload(d.id, `${platformDisplayName(d.platform)} / ${who}`, what || undefined)}
                          >
                            <MonitorPlay className="h-4 w-4" />
                          </Button>
                        )}
                        {(d.status === "downloading" || d.status === "queued" || d.status === "waiting") && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Pause"
                            disabled={busy}
                            onClick={() => void act(d.id, () => client.pauseDownload(d.id))}
                          >
                            <Pause className="h-4 w-4" />
                          </Button>
                        )}
                        {d.status === "paused" && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Resume"
                            disabled={busy}
                            onClick={() => void act(d.id, () => client.resumeDownload(d.id))}
                          >
                            <Play className="h-4 w-4" />
                          </Button>
                        )}
                        {active && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Cancel and delete what was downloaded"
                            disabled={busy}
                            onClick={() => void act(d.id, () => client.cancelDownload(d.id))}
                          >
                            <X className="h-4 w-4" />
                          </Button>
                        )}
                        {(d.status === "failed" || d.status === "cancelled") && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Try again"
                            disabled={busy}
                            onClick={() => void act(d.id, () => client.retryDownload(d.id))}
                          >
                            <RotateCcw className="h-4 w-4" />
                          </Button>
                        )}
                        {!active && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title="Remove from list"
                            disabled={busy}
                            onClick={() => void act(d.id, () => client.removeDownload(d.id))}
                          >
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        )}
                      </span>
                    </div>

                    {running && <RunningProgress d={d} progress={progressOf(d.id, live.progress)} />}

                    {!running && d.have > 0 && d.status !== "done" && d.status !== "failed" && (
                      <span className="text-xs text-muted-foreground">
                        {formatBytes(d.have)} of {formatBytes(d.size)} so far
                      </span>
                    )}

                    {note && (
                      <p className={d.status === "failed" ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>
                        {note}
                      </p>
                    )}
                  </CardContent>
                </Card>
              )
            })}
          </div>
        )}
      </div>
    </>
  )
}
