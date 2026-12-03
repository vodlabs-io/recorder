import { Trans, useTranslation } from "react-i18next"
import type { TFunction } from "i18next"
import { formatMediaLength, formatNumber, formatPercent } from "@/i18n/format"
import { useCallback, useEffect, useState } from "react"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent } from "@/components/ui/card"
import { Progress } from "@/components/ui/progress"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { Banner } from "@/components/banner"
import { ConnectionBanner } from "@/components/connection-banner"
import { appStore } from "@/state/app-state"
import {
  getDaemonClient,
  type EncodeJob,
  type EncodeProgress,
} from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { canPlayVODs, playVOD } from "@/lib/play-vod"
import { recordingName } from "@/screens/vod-archive/format"
import {
  AlertTriangle,
  ChevronDown,
  ChevronUp,
  ChevronsUp,
  Loader2,
  Pause,
  Play,
  RotateCcw,
  Trash2,
  X,
} from "lucide-react"

// The Encoding screen lists the daemon's merge/re-encode job queue: the
// running job with live progress, queued jobs (reorderable), and recent
// history. Queue contents re-pull whenever snapshot.encode.queueRev moves;
// the running job's progress streams via snapshot.encode.progress.

function basename(dir: string): string {
  const parts = dir.split(/[\\/]/).filter(Boolean)
  return parts[parts.length - 1] ?? dir
}

function jobLabel(j: EncodeJob): string {
  if (j.platform && j.username) {
    return `${platformDisplayName(j.platform)} / ${j.username}`
  }
  return basename(j.dir)
}

function statusBadge(j: EncodeJob, t: TFunction<"encoding">) {
  switch (j.status) {
    case "running":
      return (
        <Badge variant="secondary" className="font-normal">
          <Loader2 className="mr-1 h-3 w-3 animate-spin" />
          {j.stage === "copy"
            ? t("stage.copy")
            : j.stage === "finalize"
              ? t("stage.finalize")
              : t("stage.encode")}
        </Badge>
      )
    case "queued":
      return (
        <Badge variant="outline" className="font-normal">
          {t("status.queued")}
        </Badge>
      )
    case "done":
      return (
        <Badge variant="secondary" className="font-normal">
          {t("status.done")}
        </Badge>
      )
    case "failed":
      return (
        <Badge variant="destructive" className="font-normal">
          {t("status.failed")}
        </Badge>
      )
    default:
      return (
        <Badge variant="outline" className="font-normal">
          {t("status.cancelled")}
        </Badge>
      )
  }
}

// RunningProgress renders the live bar for the running job: encode-stage
// percent/ETA/speed, or copy-stage byte percent ("Copying to storage").
function RunningProgress({ progress }: { progress: EncodeProgress | null }) {
  const { t } = useTranslation("encoding", { keyPrefix: "progress" })
  const indeterminate = !progress || progress.percent < 0
  const value = indeterminate ? null : Math.min(progress.percent, 100)
  const detail = (() => {
    if (!progress) return t("starting")
    if (progress.stage === "copy") {
      return indeterminate
        ? t("copying")
        : t("copyingPercent", { percent: formatPercent(progress.percent) })
    }
    const bits: string[] = []
    if (!indeterminate) bits.push(formatPercent(progress.percent))
    if (progress.eta_sec && progress.eta_sec > 0) {
      bits.push(t("left", { time: formatMediaLength(progress.eta_sec, false) }))
    }
    if (progress.speed) bits.push(t("speed", { speed: formatNumber(progress.speed, { fractionDigits: 1 }) }))
    return bits.length > 0 ? bits.join(" • ") : t("encoding")
  })()

  return (
    <div className="flex flex-col gap-1">
      <Progress value={value} />
      <span className="text-xs text-muted-foreground">{detail}</span>
    </div>
  )
}

export default function Encoding() {
  const { t } = useTranslation("encoding")
  const { t: tc } = useTranslation("common")
  const connection = appStore((s) => s.connection)
  const connected = connection.state === "connected"
  const encode = appStore((s) => s.encode)

  const [jobs, setJobs] = useState<EncodeJob[] | null>(null)
  const [paused, setPaused] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Row-level action in flight; disables that row's buttons.
  const [busyId, setBusyId] = useState<number | null>(null)

  const refresh = useCallback(async () => {
    try {
      const q = await getDaemonClient().listEncodeQueue()
      setJobs(q.jobs)
      setPaused(q.paused)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }, [])

  // Re-pull on connect and whenever the queue's rev marker moves.
  useEffect(() => {
    if (connected) void refresh()
  }, [connected, encode.queueRev, refresh])

  const act = useCallback(
    async (id: number, fn: () => Promise<void>) => {
      setBusyId(id)
      try {
        await fn()
        await refresh()
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e))
      } finally {
        setBusyId(null)
      }
    },
    [refresh],
  )

  const togglePaused = useCallback(async () => {
    try {
      await getDaemonClient().setEncodeQueuePaused(!paused)
      await refresh()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }, [paused, refresh])

  const client = getDaemonClient()
  const canPlay = canPlayVODs()
  const queuedIds = (jobs ?? [])
    .filter((j) => j.status === "queued")
    .map((j) => j.id)

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-medium">{t("title")}</h2>
          <Button
            variant="outline"
            size="sm"
            className="ml-auto h-8"
            onClick={() => void togglePaused()}
            disabled={!connected || jobs === null}
          >
            {paused ? <Play className="h-4 w-4" /> : <Pause className="h-4 w-4" />}
            {paused ? t("resume") : t("pause")}
          </Button>
        </div>

        {paused && (
          <Banner icon={Pause}>{t("paused")}</Banner>
        )}

        {error && <p className="text-sm text-destructive">{error}</p>}

        {!connected ? (
          <p className="text-sm text-muted-foreground">{tc("daemonNotConnected")}</p>
        ) : jobs === null ? (
          <p className="text-sm text-muted-foreground">{t("loading")}</p>
        ) : jobs.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("empty")}</p>
        ) : (
          <div className="flex flex-col gap-2">
            {jobs.map((j) => {
              const busy = busyId === j.id
              const qIdx = queuedIds.indexOf(j.id)
              return (
                <Card key={j.id} className="py-0">
                  <CardContent className="flex flex-col gap-2 p-3">
                    <div className="flex items-center gap-2">
                      <span className="truncate text-sm font-medium">
                        {jobLabel(j)}
                      </span>
                      <span className="truncate text-xs text-muted-foreground">
                        {basename(j.dir)} •{" "}
                        {j.type === "convert"
                          ? t("file", { from: j.inputs[0], to: j.output })
                          : t("parts", { count: j.inputs.length, to: j.output })}
                        {!j.delete_parts && (
                          <> {j.type === "convert" ? t("keepingOriginal") : t("keepingOriginals")}</>
                        )}
                      </span>
                      <span className="ml-auto flex shrink-0 items-center gap-1">
                        {j.warning && (
                          <Tooltip>
                            <TooltipTrigger
                              render={
                                <AlertTriangle className="h-4 w-4 text-amber-500" />
                              }
                            />
                            <TooltipContent className="max-w-sm">
                              {j.warning}
                            </TooltipContent>
                          </Tooltip>
                        )}
                        {statusBadge(j, t)}

                        {j.status === "done" && canPlay && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title={t("actions.watch")}
                            onClick={() => playVOD(j.dir, j.output, { title: recordingName(j), subtitle: j.output })}
                          >
                            <Play className="h-4 w-4" />
                          </Button>
                        )}

                        {j.status === "queued" && (
                          <>
                            <Button
                              variant="ghost"
                              size="icon"
                              className="h-6 w-6"
                              title={t("actions.top")}
                              disabled={busy || qIdx <= 0}
                              onClick={() =>
                                void act(j.id, () =>
                                  client.reorderEncodeJob(j.id, "top"),
                                )
                              }
                            >
                              <ChevronsUp className="h-4 w-4" />
                            </Button>
                            <Button
                              variant="ghost"
                              size="icon"
                              className="h-6 w-6"
                              title={t("actions.up")}
                              disabled={busy || qIdx <= 0}
                              onClick={() =>
                                void act(j.id, () =>
                                  client.reorderEncodeJob(j.id, "up"),
                                )
                              }
                            >
                              <ChevronUp className="h-4 w-4" />
                            </Button>
                            <Button
                              variant="ghost"
                              size="icon"
                              className="h-6 w-6"
                              title={t("actions.down")}
                              disabled={busy || qIdx === queuedIds.length - 1}
                              onClick={() =>
                                void act(j.id, () =>
                                  client.reorderEncodeJob(j.id, "down"),
                                )
                              }
                            >
                              <ChevronDown className="h-4 w-4" />
                            </Button>
                          </>
                        )}
                        {(j.status === "queued" || j.status === "running") && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title={t("actions.cancel")}
                            disabled={busy}
                            onClick={() =>
                              void act(j.id, () => client.cancelEncodeJob(j.id))
                            }
                          >
                            <X className="h-4 w-4" />
                          </Button>
                        )}
                        {(j.status === "failed" || j.status === "cancelled") && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title={t("actions.retry")}
                            disabled={busy}
                            onClick={() =>
                              void act(j.id, () => client.retryEncodeJob(j.id))
                            }
                          >
                            <RotateCcw className="h-4 w-4" />
                          </Button>
                        )}
                        {j.status !== "running" && (
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-6 w-6"
                            title={t("actions.remove")}
                            disabled={busy}
                            onClick={() =>
                              void act(j.id, () => client.removeEncodeJob(j.id))
                            }
                          >
                            <Trash2 className="h-4 w-4" />
                          </Button>
                        )}
                      </span>
                    </div>

                    {j.status === "running" && (
                      <RunningProgress
                        progress={
                          encode.progress?.job_id === j.id
                            ? encode.progress
                            : null
                        }
                      />
                    )}

                    {j.status === "failed" && j.error && (
                      <p className="text-xs text-destructive">
                        {j.log_path ? (
                          <Trans
                            t={t}
                            i18nKey="error"
                            values={{ error: j.error, path: j.log_path }}
                            components={{ muted: <span className="text-muted-foreground" /> }}
                          />
                        ) : (
                          j.error
                        )}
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
