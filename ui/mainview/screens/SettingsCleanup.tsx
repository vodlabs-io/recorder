import { useCallback, useEffect, useMemo, useRef, useState } from "react"
import { Link } from "react-router-dom"
import { Trans, useTranslation } from "react-i18next"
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
import { formatBytes, formatDate, formatNumber } from "@/i18n/format"
import { cn } from "@/lib/utils"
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
  const { t } = useTranslation(["cleanup", "common"])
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
        setSavedNote(planId && confirm ? t("savedDeleting", { count: confirm.vods }) : t("saved"))
        setDraft(draftOf(policy))
      } catch (e) {
        setApplyError(e instanceof Error ? e.message : String(e))
      } finally {
        setApplying(false)
      }
    },
    [policy, confirm, t],
  )

  const runNow = useCallback(async (resume: boolean) => {
    setApplyError(null)
    try {
      const pv = await getDaemonClient().previewRetention()
      if (pv.vods === 0) {
        setSavedNote(t("nothingToDelete"))
        return
      }
      setConfirm({ ...pv, plan_id: pv.plan_id })
      setResumeMode(resume ? "resume" : "run")
    } catch (e) {
      setApplyError(e instanceof Error ? e.message : String(e))
    }
  }, [t])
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
      setSavedNote(t("deleting", { count: confirm.vods }))
      setConfirm(null)
    } catch (e) {
      setApplyError(e instanceof Error ? e.message : String(e))
    } finally {
      setApplying(false)
      setResumeMode("apply")
    }
  }, [confirm, resumeMode, apply, t])

  if (!connected || !status || !draft || !policy) {
    return (
      <>
        <ConnectionBanner />
        <div className="mx-auto my-4 w-full max-w-table px-4">
          <Card>
            <CardContent>
              <p className="text-sm text-muted-foreground">
                {!connected ? t("common:daemonNotConnected") : !status ? t("notSupported") : t("loading")}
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

  let applyLabel: string = t("apply.save")
  if (!draft.enabled && saved?.enabled) applyLabel = t("apply.turnOff")
  else if (draft.enabled && deletesNow > 0) {
    applyLabel = turningOn
      ? t("apply.turnOnAndDelete", { count: deletesNow })
      : t("apply.saveAndDelete", { count: deletesNow })
  } else if (turningOn) applyLabel = t("apply.turnOn")

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <CleanupSummary status={status} onHistory={() => setHistoryOpen(true)} />

        {status.paused && (
          <div className="flex items-start gap-2 rounded-md border border-yellow-500/40 bg-yellow-500/10 px-3 py-2 text-sm">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-yellow-600" />
            <div className="flex-1">
              <p className="font-medium">{t("paused.title")}</p>
              <p className="text-muted-foreground">{status.paused.message}</p>
            </div>
            <Button size="sm" variant="outline" onClick={() => void runNow(true)}>
              {t("paused.resume")}
            </Button>
          </div>
        )}

        <Card className="w-full">
          <CardContent className="space-y-6">
            <SettingsRow
              label={t("auto.label")}
              control={
                <div className="flex items-center gap-3">
                  <Switch
                    checked={draft.enabled}
                    onCheckedChange={(v) => update({ enabled: v === true })}
                    aria-label={t("auto.switch")}
                  />
                  <span className="text-sm">{t("auto.switch")}</span>
                </div>
              }
            >
              <SettingsHint>{t("auto.hint")}</SettingsHint>
            </SettingsRow>

            <LimitRow
              label={t("limits.age")}
              inputLabel={t("limits.ageInput")}
              sentence="limits.ageSentence"
              on={draft.ageOn}
              value={draft.age}
              onToggle={(v) => update({ ageOn: v })}
              onChange={(v) => update({ age: v })}
            />
            <LimitRow
              label={t("limits.storage")}
              inputLabel={t("limits.storageInput")}
              sentence="limits.storageSentence"
              on={draft.storageOn}
              value={draft.storage}
              onToggle={(v) => update({ storageOn: v })}
              onChange={(v) => update({ storage: v })}
              hint={t("limits.storageHint")}
            />
            <LimitRow
              label={t("limits.free")}
              inputLabel={t("limits.freeInput")}
              sentence="limits.freeSentence"
              on={draft.freeOn}
              value={draft.free}
              onToggle={(v) => update({ freeOn: v })}
              onChange={(v) => update({ free: v })}
              hint={t("limits.freeHint")}
            />

            <SettingsRow
              label={t("favorites.label")}
              control={
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox
                    checked={draft.keepFavorites}
                    onCheckedChange={(v) => update({ keepFavorites: v === true })}
                  />
                  {t("favorites.keep")}
                </label>
              }
            />
            {desktop && (
              <SettingsRow
                label={t("notify.label")}
                control={
                  <label className="flex items-center gap-2 text-sm">
                    <Checkbox
                      checked={draft.notify}
                      onCheckedChange={(v) => update({ notify: v === true })}
                    />
                    {t("notify.check")}
                  </label>
                }
              />
            )}

            <SettingsRow label={t("preview.label")} align="start" control={
              <PreviewPanel
                preview={preview}
                error={previewError}
                when={!draft.enabled ? "off" : dirty ? "save" : "now"}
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
                  {t("apply.discard")}
                </Button>
              )}
              {status.active && !dirty && (
                <Button variant="outline" onClick={() => void runNow(false)}>
                  <Trash2 className="h-4 w-4" />
                  {t("apply.cleanUpNow")}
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
              {resumeMode === "resume"
                ? t("confirm.resumeTitle", { count: confirm?.vods ?? 0 })
                : t("confirm.title", { count: confirm?.vods ?? 0 })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirm && (
                <Trans
                  t={t}
                  i18nKey={confirm.oldest ? "confirm.freesDated" : "confirm.frees"}
                  values={{
                    size: formatBytes(confirm.bytes),
                    from: formatDate(confirm.oldest ?? "", "date"),
                    to: formatDate(confirm.newest ?? confirm.oldest ?? "", "date"),
                  }}
                  components={{ strong: <span className="font-medium text-foreground" /> }}
                />
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {confirm && confirm.skipped.protected > 0 && (
            <p className="text-xs text-muted-foreground">
              {t("confirm.protected", { count: confirm.skipped.protected })}
            </p>
          )}
          <p className="text-xs text-muted-foreground">
            {t("confirm.warning")}
          </p>
          <AlertDialogFooter>
            <Button variant="outline" onClick={() => setListOpen(true)}>
              {t("confirm.seeWhich")}
            </Button>
            <AlertDialogCancel disabled={applying}>{t("confirm.cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault()
                void confirmDelete()
              }}
              disabled={applying}
              className="bg-destructive text-white hover:bg-destructive/90"
            >
              {applying && <Loader2 className="mr-1 h-4 w-4 animate-spin" />}
              {t("confirm.delete", { count: confirm?.vods ?? 0 })}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}

// LimitRow is one limit: a checkbox and a sentence with the number to type in
// it ("Delete recordings older than [30] days").
function LimitRow({
  label,
  inputLabel,
  sentence,
  on,
  value,
  hint,
  onToggle,
  onChange,
}: {
  label: string
  inputLabel: string
  sentence: "limits.ageSentence" | "limits.storageSentence" | "limits.freeSentence"
  on: boolean
  value: string
  hint?: string
  onToggle: (on: boolean) => void
  onChange: (v: string) => void
}) {
  const { t } = useTranslation("cleanup")
  return (
    <SettingsRow
      label={label}
      control={
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Checkbox checked={on} onCheckedChange={(v) => onToggle(v === true)} aria-label={label} />
          <span className={cn("flex flex-wrap items-center gap-2", !on && "text-muted-foreground")}>
            <Trans
              t={t}
              i18nKey={sentence}
              components={{
                input: (
                  <Input
                    type="number"
                    min={1}
                    className="h-8 w-24 text-foreground"
                    value={value}
                    disabled={!on}
                    onChange={(e) => onChange(e.target.value)}
                    aria-label={inputLabel}
                  />
                ),
              }}
            />
          </span>
        </div>
      }
    >
      {hint && <SettingsHint>{hint}</SettingsHint>}
    </SettingsRow>
  )
}

type PreviewWhen = "off" | "save" | "now"

function PreviewPanel({
  preview,
  error,
  when,
  noLimits,
  onShowList,
}: {
  preview: RetentionPreview | null
  error: string | null
  when: PreviewWhen
  noLimits: boolean
  onShowList: () => void
}) {
  const { t } = useTranslation("cleanup", { keyPrefix: "preview" })
  if (noLimits) {
    return <p className="text-sm text-muted-foreground">{t("noLimits")}</p>
  }
  if (error) return <p className="text-sm text-destructive">{error}</p>
  if (!preview) return <p className="text-sm text-muted-foreground shimmer">{t("working")}</p>
  return (
    <div className="space-y-2 text-sm">
      {preview.vods === 0 ? (
        <p>{when === "off" ? t("nothingOff") : when === "save" ? t("nothingSave") : t("nothingNow")}</p>
      ) : (
        <p>
          <Trans
            t={t}
            i18nKey={
              preview.oldest
                ? when === "off" ? "deletesDatedOff" : when === "save" ? "deletesDatedSave" : "deletesDatedNow"
                : when === "off" ? "deletesOff" : when === "save" ? "deletesSave" : "deletesNow"
            }
            count={preview.vods}
            values={{
              size: formatBytes(preview.bytes),
              from: formatDate(preview.oldest ?? "", "date"),
              to: formatDate(preview.newest ?? preview.oldest ?? "", "date"),
            }}
            components={{
              strong: <span className="font-medium" />,
              list: <button className="underline underline-offset-2" onClick={onShowList} />,
            }}
          />
        </p>
      )}
      {preview.skipped.protected > 0 && (
        <p className="text-muted-foreground">
          {t("keepsProtected", {
            count: preview.skipped.protected,
            size: formatBytes(preview.skipped.protected_bytes),
          })}
        </p>
      )}
      {preview.skipped.fresh > 0 && (
        <p className="text-muted-foreground">{t("keepsFresh", { count: preview.skipped.fresh })}</p>
      )}
      {preview.keeps_days != null && (
        <p className="text-muted-foreground">
          {preview.rate_per_day > 0
            ? t("keepsAtRate", {
                size: formatBytes(preview.rate_per_day),
                count: Math.max(1, Math.round(preview.keeps_days)),
              })
            : t("keeps", { count: Math.round(preview.keeps_days) })}
        </p>
      )}
      {preview.warnings.map((w) => (
        <p key={w.code + (w.disk ?? "")} className="flex items-start gap-1.5 text-yellow-700 dark:text-yellow-500">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
          {w.message}
        </p>
      ))}
      {preview.scanning && <p className="text-xs text-muted-foreground">{t("scanning")}</p>}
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
  const { t } = useTranslation("cleanup", { keyPrefix: "summary" })
  const last = status.last_run
  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="text-sm">{t("title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid grid-cols-2 gap-x-6 gap-y-1 text-sm sm:grid-cols-4">
          <Stat label={t("recordings")} value={formatNumber(status.vods)} />
          <Stat label={t("archiveSize")} value={formatBytes(status.bytes)} />
          <Stat label={t("protected")} value={formatNumber(status.protected.vods)} />
          <Stat label={t("favorites")} value={formatNumber(status.favorites)} />
          <Stat
            label={t("lastCleanup")}
            value={last ? formatClock(last.finished_at || last.started_at) : t("noneYet")}
          />
          <Stat
            label={t("nextCleanup")}
            value={status.active && status.next_run_at ? formatClock(status.next_run_at) : t("off")}
          />
          <Stat label={t("freed30d")} value={formatBytes(status.freed_30d)} />
          <Stat
            label={t("deletingSoon")}
            value={status.active ? recordingsLabel(status.due_week.vods) : "—"}
            detail={status.active && status.due_week.vods > 0 ? t("withinWeek") : undefined}
          />
        </div>
        {status.scan_vods > 0 && (
          <p className="text-xs text-muted-foreground">
            {t("scan", { count: status.scan_vods, size: formatBytes(status.scan_bytes) })}
          </p>
        )}
        <StorageBars />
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
            {t("history")}
          </button>
          <Link className="underline underline-offset-2" to="/vods?tab=soon">
            {t("deletingSoon")}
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
  const { t } = useTranslation("cleanup", { keyPrefix: "protection" })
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
          <Lock className="h-4 w-4" /> {t("title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-6">
        <SettingsRow
          label={t("platforms")}
          align="start"
          control={
            <div className="flex flex-wrap items-center gap-2">
              {platformRules.map((r) => (
                <span
                  key={r.platform}
                  className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-sm"
                  title={t("platformCovers", { count: r.vods, size: formatBytes(r.bytes) })}
                >
                  {platformDisplayName(r.platform)}
                  <span className="text-muted-foreground">({r.vods})</span>
                  <button
                    aria-label={t("stopProtecting", { platform: platformDisplayName(r.platform) })}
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
                    <SelectValue placeholder={t("protectPlatform")}>
                      {() => t("protectPlatform")}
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
          <SettingsHint>{t("platformsHint")}</SettingsHint>
        </SettingsRow>
        <SettingsRow
          label={t("streamers")}
          align="start"
          control={
            streamerRules.length === 0 ? (
              <p className="text-sm text-muted-foreground">{t("none")}</p>
            ) : (
              <ul className="space-y-1 text-sm">
                {streamerRules.map((r) => (
                  <li key={r.platform + r.username} className="flex items-center gap-2">
                    <span className="truncate">{r.username}</span>
                    <span className="text-muted-foreground">
                      {t("streamerCovers", {
                        platform: platformDisplayName(r.platform),
                        count: r.vods,
                        size: formatBytes(r.bytes),
                      })}
                    </span>
                    <Button
                      size="xs"
                      variant="ghost"
                      className="ml-auto"
                      onClick={() =>
                        void set({ scope: "streamer", platform: r.platform, username: r.username }, false)
                      }
                    >
                      {t("remove")}
                    </Button>
                  </li>
                ))}
              </ul>
            )
          }
        >
          <SettingsHint>{t("streamersHint")}</SettingsHint>
        </SettingsRow>
        <SettingsRow
          label={t("recordings")}
          control={
            <p className="text-sm">
              <Trans
                t={t}
                i18nKey="byVod"
                count={status?.protected.by_vod ?? 0}
                components={{ a: <Link className="underline underline-offset-2" to="/vods?tab=protected" /> }}
              />
            </p>
          }
        />
        {error && <p className="text-sm text-destructive">{error}</p>}
      </CardContent>
    </Card>
  )
}
