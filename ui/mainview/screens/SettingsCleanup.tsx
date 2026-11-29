import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import { Link } from "react-router-dom"
import { AlertTriangle, Loader2, Lock, Trash2, X } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { ConnectionBanner } from "@/components/connection-banner"
import { SettingsHint, SettingsRow } from "@/components/settings-row"
import { StorageBars } from "@/components/storage-space"
import { appStore } from "@/state/app-state"
import { useRecordings } from "@/state/vods"
import {
  daysToPolicy,
  describePolicy,
  formatClock,
  gbToPolicy,
  parseDays,
  parseGB,
  recordingsLabel,
  useRetentionStatus,
} from "@/state/retention"
import {
  getDaemonClient,
  type ProtectionRule,
  type RetentionPolicy,
  type RetentionPreview,
  type RetentionStatus,
} from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { formatBytes } from "@/lib/utils"
import { PreviewListDialog, CleanupHistorySheet } from "./vod-archive/cleanup"

// The editable form of a policy. Unticking a limit keeps its number, so
// ticking it again brings the same value back.
type Draft = {
  enabled: boolean
  ageOn: boolean
  age: string
  storageOn: boolean
  storage: string
  freeOn: boolean
  free: string
  keepFavorites: boolean
  notify: boolean
}

function draftOf(p: RetentionPolicy): Draft {
  return {
    enabled: p.enabled,
    ageOn: p.max_age !== "",
    age: String(parseDays(p.max_age) ?? 30),
    storageOn: p.max_storage !== "",
    storage: String(parseGB(p.max_storage) ?? 500),
    freeOn: p.min_free_space !== "",
    free: String(parseGB(p.min_free_space) ?? 50),
    keepFavorites: p.keep_favorites,
    notify: p.notify,
  }
}

function policyOf(d: Draft): RetentionPolicy {
  const days = Number.parseFloat(d.age)
  const storage = Number.parseFloat(d.storage)
  const free = Number.parseFloat(d.free)
  return {
    enabled: d.enabled,
    max_age: d.ageOn && days > 0 ? daysToPolicy(days) : "",
    max_storage: d.storageOn && storage > 0 ? gbToPolicy(storage) : "",
    min_free_space: d.freeOn && free > 0 ? gbToPolicy(free) : "",
    keep_favorites: d.keepFavorites,
    notify: d.notify,
  }
}

function samePolicy(a: RetentionPolicy, b: RetentionPolicy): boolean {
  return (
    a.enabled === b.enabled &&
    a.max_age === b.max_age &&
    a.max_storage === b.max_storage &&
    a.min_free_space === b.min_free_space &&
    a.keep_favorites === b.keep_favorites &&
    a.notify === b.notify
  )
}

const PREVIEW_DEBOUNCE_MS = 300

// Settings › Cleanup: the retention policy, a live preview of what it deletes,
// and the protection rules. Saved with Apply rather than as the other tabs
// save, because a policy that deletes recordings now needs a confirmation the
// daemon checks.
export default function SettingsCleanup() {
  const connection = appStore((s) => s.connection)
  const connected = connection.state === "connected"
  const status = useRetentionStatus()
  const desktop = getDaemonClient().capabilities.openPath

  const [draft, setDraft] = useState<Draft | null>(null)
  const saved = status?.policy
  useEffect(() => {
    if (saved && draft === null) setDraft(draftOf(saved))
  }, [saved, draft])

  const policy = useMemo(() => (draft ? policyOf(draft) : null), [draft])
  const dirty = !!(policy && saved && !samePolicy(policy, saved))

  // Live preview of the draft, as if it were on.
  const [preview, setPreview] = useState<RetentionPreview | null>(null)
  const [previewError, setPreviewError] = useState<string | null>(null)
  const seq = useRef(0)
  useEffect(() => {
    if (!connected || !policy) return
    const n = ++seq.current
    const t = setTimeout(() => {
      getDaemonClient()
        .previewRetention({ ...policy, enabled: true })
        .then((p) => {
          if (n === seq.current) {
            setPreview(p)
            setPreviewError(null)
          }
        })
        .catch((e) => {
          if (n === seq.current) setPreviewError(e instanceof Error ? e.message : String(e))
        })
    }, PREVIEW_DEBOUNCE_MS)
    return () => clearTimeout(t)
    // status.updated_at re-previews when the archive or disks change.
  }, [connected, policy, status?.updated_at])

  const [applying, setApplying] = useState(false)
  const [applyError, setApplyError] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<RetentionPreview | null>(null)
  const [savedNote, setSavedNote] = useState<string | null>(null)
  const [listOpen, setListOpen] = useState(false)
  const [historyOpen, setHistoryOpen] = useState(false)

  const apply = useCallback(
    async (planId?: string) => {
      if (!policy) return
      setApplying(true)
      setApplyError(null)
      try {
        const res = await getDaemonClient().applyRetention(policy, planId)
        if (!res.applied && res.preview) {
          setConfirm(res.preview)
          return
        }
        setConfirm(null)
        setSavedNote(
          planId && confirm ? `Saved. Deleting ${recordingsLabel(confirm.vods)} now.` : "Saved.",
        )
        setDraft(draftOf(policy))
      } catch (e) {
        setApplyError(e instanceof Error ? e.message : String(e))
      } finally {
        setApplying(false)
      }
    },
    [policy, confirm],
  )

  const runNow = useCallback(async (resume: boolean) => {
    setApplyError(null)
    try {
      const pv = await getDaemonClient().previewRetention()
      if (pv.vods === 0) {
        setSavedNote("Nothing to delete right now.")
        return
      }
      setConfirm({ ...pv, plan_id: pv.plan_id })
      setResumeMode(resume ? "resume" : "run")
    } catch (e) {
      setApplyError(e instanceof Error ? e.message : String(e))
    }
  }, [])
  const [resumeMode, setResumeMode] = useState<"apply" | "run" | "resume">("apply")

  const confirmDelete = useCallback(async () => {
    if (!confirm?.plan_id) return
    if (resumeMode === "apply") {
      await apply(confirm.plan_id)
      return
    }
    setApplying(true)
    try {
      await getDaemonClient().runRetention(confirm.plan_id, resumeMode === "resume")
      setSavedNote(`Deleting ${recordingsLabel(confirm.vods)} now.`)
      setConfirm(null)
    } catch (e) {
      setApplyError(e instanceof Error ? e.message : String(e))
    } finally {
      setApplying(false)
      setResumeMode("apply")
    }
  }, [confirm, resumeMode, apply])

  if (!connected || !status || !draft || !policy) {
    return (
      <>
        <ConnectionBanner />
        <div className="mx-auto my-4 w-full max-w-table px-4">
          <Card>
            <CardContent>
              <p className="text-sm text-muted-foreground">
                {!connected
                  ? "Daemon not connected."
                  : !status
                    ? "This recorder's daemon doesn't support automatic cleanup yet. Update it from the Update page."
                    : "Loading…"}
              </p>
            </CardContent>
          </Card>
        </div>
      </>
    )
  }

  const update = (patch: Partial<Draft>) => {
    setSavedNote(null)
    setDraft((d) => (d ? { ...d, ...patch } : d))
  }
  const turningOn = draft.enabled && !saved?.enabled
  const deletesNow = preview && draft.enabled && dirty ? preview.vods : 0
  const noLimits = !policy.max_age && !policy.max_storage && !policy.min_free_space

  let applyLabel = "Save"
  if (!draft.enabled && saved?.enabled) applyLabel = "Turn off"
  else if (draft.enabled && deletesNow > 0) {
    applyLabel = `${turningOn ? "Turn on and delete" : "Save and delete"} ${recordingsLabel(deletesNow)}`
  } else if (turningOn) applyLabel = "Turn on"

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <CleanupSummary status={status} onHistory={() => setHistoryOpen(true)} />

        {status.paused && (
          <div className="flex items-start gap-2 rounded-md border border-yellow-500/40 bg-yellow-500/10 px-3 py-2 text-sm">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-yellow-600" />
            <div className="flex-1">
              <p className="font-medium">Cleanup is paused</p>
              <p className="text-muted-foreground">{status.paused.message}</p>
            </div>
            <Button size="sm" variant="outline" onClick={() => void runNow(true)}>
              Review and resume
            </Button>
          </div>
        )}

        <Card className="w-full">
          <CardContent className="space-y-6">
            <SettingsRow
              label="Automatic cleanup"
              control={
                <div className="flex items-center gap-3">
                  <Switch
                    checked={draft.enabled}
                    onCheckedChange={(v) => update({ enabled: v === true })}
                    aria-label="Delete old recordings automatically"
                  />
                  <span className="text-sm">Delete old recordings automatically</span>
                </div>
              }
            >
              <SettingsHint>
                Cleanup deletes whole recordings in your download and archive folders, oldest
                first, when any limit below is passed. It never touches scan folders, protected
                recordings, recordings still being processed or moved, or one that is playing.
                New recordings are kept for at least a day.
              </SettingsHint>
            </SettingsRow>

            <LimitRow
              label="Maximum age"
              on={draft.ageOn}
              value={draft.age}
              unit="days"
              before="Delete recordings older than"
              onToggle={(v) => update({ ageOn: v })}
              onChange={(v) => update({ age: v })}
            />
            <LimitRow
              label="Storage limit"
              on={draft.storageOn}
              value={draft.storage}
              unit="GB"
              before="Use at most"
              after="for recordings"
              onToggle={(v) => update({ storageOn: v })}
              onChange={(v) => update({ storage: v })}
              hint="Counts every recording in the download and archive folders together, including what is recording now."
            />
            <LimitRow
              label="Free space"
              on={draft.freeOn}
              value={draft.free}
              unit="GB"
              before="Keep at least"
              after="free on each disk"
              onToggle={(v) => update({ freeOn: v })}
              onChange={(v) => update({ free: v })}
              hint="Applies to each disk that holds your download or archive folder, and deletes the oldest recordings on that disk."
            />

            <SettingsRow
              label="Favorites"
              control={
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox
                    checked={draft.keepFavorites}
                    onCheckedChange={(v) => update({ keepFavorites: v === true })}
                  />
                  Never delete favorites
                </label>
              }
            />
            {desktop && (
              <SettingsRow
                label="Notifications"
                control={
                  <label className="flex items-center gap-2 text-sm">
                    <Checkbox
                      checked={draft.notify}
                      onCheckedChange={(v) => update({ notify: v === true })}
                    />
                    Notify me when recordings are deleted
                  </label>
                }
              />
            )}

            <SettingsRow label="Preview" align="start" control={
              <PreviewPanel
                preview={preview}
                error={previewError}
                when={!draft.enabled ? "if you turn it on" : dirty ? "when you save" : "if you clean up now"}
                noLimits={noLimits}
                onShowList={() => setListOpen(true)}
              />
            } />

            <div className="flex flex-wrap items-center gap-3 pt-2">
              <Button
                onClick={() => {
                  setResumeMode("apply")
                  void apply()
                }}
                disabled={applying || !dirty || (draft.enabled && noLimits)}
                variant={deletesNow > 0 ? "destructive" : "default"}
              >
                {applying && <Loader2 className="h-4 w-4 animate-spin" />}
                {applyLabel}
              </Button>
              {dirty && (
                <Button variant="ghost" onClick={() => setDraft(draftOf(saved!))} disabled={applying}>
                  Discard changes
                </Button>
              )}
              {status.active && !dirty && (
                <Button variant="outline" onClick={() => void runNow(false)}>
                  <Trash2 className="h-4 w-4" />
                  Clean up now
                </Button>
              )}
              {savedNote && <span className="text-sm text-muted-foreground">{savedNote}</span>}
              {applyError && <span className="text-sm text-destructive">{applyError}</span>}
            </div>
          </CardContent>
        </Card>

        <ProtectionCard />
      </div>

      <PreviewListDialog
        preview={preview}
        open={listOpen}
        onOpenChange={setListOpen}
      />
      <CleanupHistorySheet open={historyOpen} onOpenChange={setHistoryOpen} />

      <AlertDialog open={confirm !== null} onOpenChange={(o) => !o && !applying && setConfirm(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {resumeMode === "resume" ? "Resume cleanup and delete " : "Delete "}
              {confirm ? recordingsLabel(confirm.vods) : ""} now?
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirm && (
                <>
                  This frees{" "}
                  <span className="font-medium text-foreground">{formatBytes(confirm.bytes)}</span>
                  {confirm.oldest && (
                    <>
                      {" "}· recorded {new Date(confirm.oldest).toLocaleDateString()} –{" "}
                      {new Date(confirm.newest ?? confirm.oldest).toLocaleDateString()}
                    </>
                  )}
                </>
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {confirm && confirm.skipped.protected > 0 && (
            <p className="text-xs text-muted-foreground">
              {recordingsLabel(confirm.skipped.protected)} the policy covers{" "}
              {confirm.skipped.protected === 1 ? "is" : "are"} kept: protected.
            </p>
          )}
          <p className="text-xs text-muted-foreground">
            Whole recording folders are deleted. This cannot be undone. Each one is listed in the
            cleanup history.
          </p>
          <AlertDialogFooter>
            <Button variant="outline" onClick={() => setListOpen(true)}>
              See which
            </Button>
            <AlertDialogCancel disabled={applying}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                void confirmDelete()
              }}
              disabled={applying}
              className="bg-destructive text-white hover:bg-destructive/90"
            >
              {applying && <Loader2 className="mr-1 h-4 w-4 animate-spin" />}
              Delete {confirm ? confirm.vods : ""} permanently
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}

function LimitRow({
  label,
  on,
  value,
  unit,
  before,
  after,
  hint,
  onToggle,
  onChange,
}: {
  label: string
  on: boolean
  value: string
  unit: string
  before: string
  after?: string
  hint?: string
  onToggle: (on: boolean) => void
  onChange: (v: string) => void
}) {
  return (
    <SettingsRow
      label={label}
      control={
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Checkbox checked={on} onCheckedChange={(v) => onToggle(v === true)} aria-label={label} />
          <span className={on ? "" : "text-muted-foreground"}>{before}</span>
          <Input
            type="number"
            min={1}
            className="h-8 w-24"
            value={value}
            disabled={!on}
            onChange={(e) => onChange(e.target.value)}
            aria-label={`${label} (${unit})`}
          />
          <span className={on ? "" : "text-muted-foreground"}>
            {unit}
            {after ? ` ${after}` : ""}
          </span>
        </div>
      }
    >
      {hint && <SettingsHint>{hint}</SettingsHint>}
    </SettingsRow>
  )
}

function PreviewPanel({
  preview,
  error,
  when,
  noLimits,
  onShowList,
}: {
  preview: RetentionPreview | null
  error: string | null
  when: string
  noLimits: boolean
  onShowList: () => void
}) {
  if (noLimits) {
    return <p className="text-sm text-muted-foreground">Set at least one limit to see what cleanup would do.</p>
  }
  if (error) return <p className="text-sm text-destructive">{error}</p>
  if (!preview) return <p className="text-sm text-muted-foreground shimmer">Working out what this deletes…</p>
  return (
    <div className="space-y-2 text-sm">
      {preview.vods === 0 ? (
        <p>Nothing would be deleted {when}.</p>
      ) : (
        <p>
          Deletes <span className="font-medium">{recordingsLabel(preview.vods)}</span> (
          {formatBytes(preview.bytes)}) {when}
          {preview.oldest && (
            <>
              , recorded {new Date(preview.oldest).toLocaleDateString()} –{" "}
              {new Date(preview.newest ?? preview.oldest).toLocaleDateString()}
            </>
          )}
          .{" "}
          <button className="underline underline-offset-2" onClick={onShowList}>
            See which
          </button>
        </p>
      )}
      {preview.skipped.protected > 0 && (
        <p className="text-muted-foreground">
          Keeps {recordingsLabel(preview.skipped.protected)} it would otherwise delete, because
          they are protected ({formatBytes(preview.skipped.protected_bytes)}).
        </p>
      )}
      {preview.skipped.fresh > 0 && (
        <p className="text-muted-foreground">
          Keeps {recordingsLabel(preview.skipped.fresh)} made in the last 24 hours.
        </p>
      )}
      {preview.keeps_days != null && (
        <p className="text-muted-foreground">
          {preview.rate_per_day > 0
            ? `At your recent rate (about ${formatBytes(preview.rate_per_day)} a day) this keeps about ${Math.max(1, Math.round(preview.keeps_days))} days of recordings.`
            : `This keeps about ${Math.round(preview.keeps_days)} days of recordings.`}
        </p>
      )}
      {preview.warnings.map((w) => (
        <p key={w.code + (w.disk ?? "")} className="flex items-start gap-1.5 text-yellow-700 dark:text-yellow-500">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          {w.message}
        </p>
      ))}
      {preview.scanning && (
        <p className="text-xs text-muted-foreground">The archive is still being scanned, so this may change.</p>
      )}
    </div>
  )
}

export function CleanupSummary({
  status,
  onHistory,
}: {
  status: RetentionStatus
  onHistory: () => void
}) {
  const last = status.last_run
  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="text-sm">Recordings and disk space</CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid grid-cols-2 gap-x-6 gap-y-1 text-sm sm:grid-cols-4">
          <Stat label="Recordings" value={status.vods.toLocaleString()} />
          <Stat label="Archive size" value={formatBytes(status.bytes)} />
          <Stat label="Protected" value={status.protected.vods.toLocaleString()} />
          <Stat label="Favorites" value={status.favorites.toLocaleString()} />
          <Stat
            label="Last cleanup"
            value={last ? `${formatClock(last.finished_at || last.started_at)}` : "None yet"}
            detail={last ? `freed ${formatBytes(last.freed_bytes)}` : undefined}
          />
          <Stat
            label="Next cleanup"
            value={status.active && status.next_run_at ? formatClock(status.next_run_at) : "Off"}
          />
          <Stat label="Freed in 30 days" value={formatBytes(status.freed_30d)} />
          <Stat
            label="Deleting soon"
            value={status.active ? recordingsLabel(status.due_week.vods) : "—"}
            detail={status.active && status.due_week.vods > 0 ? "within a week" : undefined}
          />
        </div>
        {status.scan_vods > 0 && (
          <p className="text-xs text-muted-foreground">
            Plus {recordingsLabel(status.scan_vods)} ({formatBytes(status.scan_bytes)}) in scan
            folders, which cleanup never counts or deletes.
          </p>
        )}
        <StorageBars />
        {status.unprocessed.length > 0 && (
          // The folders are in the tooltip: a list of paths here drowns the card.
          <p
            className="text-xs text-muted-foreground"
            title={status.unprocessed.map((u) => u.dir).join("\n")}
          >
            {status.unprocessed.length} unprocessed (
            {formatBytes(status.unprocessed.reduce((n, u) => n + u.bytes, 0))}), not cleaned up.
          </p>
        )}
        {status.attention
          .filter((a) => a.code !== "safety_stop" && a.code !== "store_reset")
          .map((a) => (
            <p key={a.code + (a.path ?? "")} className="flex items-start gap-1.5 text-sm text-yellow-700 dark:text-yellow-500">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              {a.message}
            </p>
          ))}
        <div className="flex gap-3 text-sm">
          <button className="underline underline-offset-2" onClick={onHistory}>
            Cleanup history
          </button>
          <Link className="underline underline-offset-2" to="/vods?tab=soon">
            Deleting soon
          </Link>
          <span className="text-muted-foreground">{describePolicy(status.policy)}</span>
        </div>
      </CardContent>
    </Card>
  )
}

function Stat({ label, value, detail }: { label: string; value: string; detail?: string }) {
  return (
    <div className="min-w-0">
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="truncate font-medium tabular-nums">
        {value}
        {detail && <span className="font-normal text-muted-foreground"> · {detail}</span>}
      </div>
    </div>
  )
}

// ProtectionCard lists the platform and streamer rules, with what each covers.
function ProtectionCard() {
  const status = useRetentionStatus()
  const { sessions } = useRecordings(true)
  const [rules, setRules] = useState<ProtectionRule[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [adding, setAdding] = useState("")

  useEffect(() => {
    getDaemonClient()
      .getProtectionRules()
      .then(setRules)
      .catch((e) => setError(e instanceof Error ? e.message : String(e)))
  }, [status?.protected.by_platform, status?.protected.by_streamer])

  const set = async (rule: Omit<ProtectionRule, "created_at" | "vods" | "bytes">, on: boolean) => {
    setError(null)
    try {
      setRules(await getDaemonClient().setProtectionRule({ ...rule, protected: on }))
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }

  const platforms = useMemo(() => {
    const set = new Set<string>()
    for (const s of sessions) if (s.platform) set.add(s.platform)
    for (const r of rules ?? []) if (r.scope === "platform") set.delete(r.platform)
    return [...set].sort()
  }, [sessions, rules])

  const platformRules = (rules ?? []).filter((r) => r.scope === "platform")
  const streamerRules = (rules ?? []).filter((r) => r.scope === "streamer")

  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-sm">
          <Lock className="h-4 w-4" /> Protected from cleanup
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-6">
        <SettingsRow
          label="Platforms"
          align="start"
          control={
            <div className="flex flex-wrap items-center gap-2">
              {platformRules.map((r) => (
                <span
                  key={r.platform}
                  className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-sm"
                  title={`${recordingsLabel(r.vods)} · ${formatBytes(r.bytes)}`}
                >
                  {platformDisplayName(r.platform)}
                  <span className="text-muted-foreground">({r.vods})</span>
                  <button
                    aria-label={`Stop protecting ${platformDisplayName(r.platform)}`}
                    onClick={() => void set({ scope: "platform", platform: r.platform }, false)}
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </span>
              ))}
              {platforms.length > 0 && (
                <Select
                  value={adding}
                  onValueChange={(v) => {
                    if (!v) return
                    setAdding("")
                    void set({ scope: "platform", platform: v }, true)
                  }}
                >
                  <SelectTrigger className="h-8 w-44">
                    <SelectValue placeholder="Protect a platform…">
                      {() => "Protect a platform…"}
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    {platforms.map((p) => (
                      <SelectItem key={p} value={p}>
                        {platformDisplayName(p)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </div>
          }
        >
          <SettingsHint>Every recording from a platform, including future ones.</SettingsHint>
        </SettingsRow>
        <SettingsRow
          label="Streamers"
          align="start"
          control={
            streamerRules.length === 0 ? (
              <p className="text-sm text-muted-foreground">None</p>
            ) : (
              <ul className="space-y-1 text-sm">
                {streamerRules.map((r) => (
                  <li key={r.platform + r.username} className="flex items-center gap-2">
                    <span className="truncate">{r.username}</span>
                    <span className="text-muted-foreground">
                      {platformDisplayName(r.platform)} · {recordingsLabel(r.vods)} ·{" "}
                      {formatBytes(r.bytes)}
                    </span>
                    <Button
                      size="xs"
                      variant="ghost"
                      className="ml-auto"
                      onClick={() =>
                        void set({ scope: "streamer", platform: r.platform, username: r.username }, false)
                      }
                    >
                      Remove
                    </Button>
                  </li>
                ))}
              </ul>
            )
          }
        >
          <SettingsHint>
            Protect a streamer from their options on the Dashboard, or from a recording's menu in
            the VOD Archive. Removing a streamer's protection keeps the recordings you protected
            one by one.
          </SettingsHint>
        </SettingsRow>
        <SettingsRow
          label="Recordings"
          control={
            <p className="text-sm">
              {recordingsLabel(status?.protected.by_vod ?? 0)} protected one by one ·{" "}
              <Link className="underline underline-offset-2" to="/vods?tab=protected">
                Show protected
              </Link>
            </p>
          }
        />
        {error && <p className="text-sm text-destructive">{error}</p>}
      </CardContent>
    </Card>
  )
}
