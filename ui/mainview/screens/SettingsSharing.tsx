import { useMemo, useState } from "react"
import { useTranslation } from "react-i18next"
import { AlertTriangle, EyeOff, LogIn, Share2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Progress } from "@/components/ui/progress"
import { Switch } from "@/components/ui/switch"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { ConnectionBanner } from "@/components/connection-banner"
import { SettingsHint, SettingsRow } from "@/components/settings-row"
import { appStore } from "@/state/app-state"
import { useCloudAccount, useShareStatus } from "@/state/sharing"
import {
  blockedText,
  describeExclusion,
  hashRateOptions,
  isShared,
  reasonText,
  sameExclusion,
  stateText,
} from "@/lib/sharing"
import { getDaemonClient, type ShareExclusion, type ShareStatus, type ShareVOD } from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { formatBytes, formatDate } from "@/i18n/format"

// What Sharing sends and keeps, in the Recorder's own docs.
const DATA_DOC_URL = "https://github.com/vodlabs-io/recorder/blob/main/docs/data.md#sharing"

// How many VODs the list shows before "Show more".
const PAGE = 100

type Filter = "all" | "shared" | "not_shared"

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// Settings › Sharing: the switch, where each VOD stands, and what is kept out.
// Every change goes to this machine's daemon only; nothing outside it can turn
// Sharing on or change what it shares.
export default function SettingsSharing() {
  const { t } = useTranslation("sharing")
  const connected = appStore((s) => s.connection.state === "connected")
  const account = useCloudAccount()
  const { status, error, apply } = useShareStatus(true)
  const [changeError, setChangeError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  // change runs one share.* call and shows the status it answers with.
  const change = async (call: () => Promise<ShareStatus>) => {
    setBusy(true)
    setChangeError(null)
    try {
      apply(await call())
    } catch (err) {
      setChangeError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  if (!account?.linked) {
    return (
      <>
        <ConnectionBanner />
        <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
          <SignInCard />
        </div>
      </>
    )
  }

  const client = getDaemonClient()
  const blocked = blockedText(status?.blocked)

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        {blocked && status?.enabled && (
          <Notice title={t("notice.blocked")} text={blocked} />
        )}
        {status?.last_error && status.enabled && !blocked && (
          <Notice title={t("notice.unreachable")} text={status.last_error} />
        )}

        <Card className="w-full">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm">
              <Share2 className="h-4 w-4" /> {t("title")}
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-6">
            <SettingsRow
              label={t("share")}
              align="start"
              control={
                <div className="flex items-center gap-3">
                  <Switch
                    checked={status?.enabled ?? false}
                    disabled={!connected || !status || busy}
                    onCheckedChange={(v) => void change(() => client.setSharing({ enabled: v === true }))}
                  />
                  <span className="text-sm text-muted-foreground">
                    {t(status?.enabled ? "on" : "off", { account: account.email ?? t("yourAccount") })}
                  </span>
                </div>
              }
            >
              <SettingsHint>
                {t("hint")}{" "}
                <button
                  className="underline underline-offset-2"
                  onClick={() => void client.openExternal(DATA_DOC_URL)}
                >
                  {t("whatsSent")}
                </button>
              </SettingsHint>
            </SettingsRow>

            {status && <Summary status={status} />}

            {status && (
              <HashRateRow
                rate={status.hash_rate}
                disabled={!connected || busy}
                onChange={(r) => void change(() => client.setSharing({ hash_rate: r }))}
              />
            )}

            {(error || changeError) && (
              <p className="text-sm text-destructive">{changeError ?? error}</p>
            )}
          </CardContent>
        </Card>

        {status && (
          <ExclusionsCard
            status={status}
            disabled={!connected || busy}
            onInclude={(e) => void change(() => client.includeInSharing(e))}
            onExclude={(e) => void change(() => client.excludeFromSharing(e))}
          />
        )}

        {status?.vods && (
          <VODsCard
            vods={status.vods}
            exclusions={status.exclusions}
            disabled={!connected || busy}
            onInclude={(e) => void change(() => client.includeInSharing(e))}
            onExclude={(e) => void change(() => client.excludeFromSharing(e))}
          />
        )}
      </div>
    </>
  )
}

function Notice({ title, text }: { title: string; text: string }) {
  return (
    <div className="flex items-start gap-2 rounded-md border border-yellow-500/40 bg-yellow-500/10 px-3 py-2 text-sm">
      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-yellow-600" />
      <div className="flex-1">
        <p className="font-medium">{title}</p>
        <p className="text-muted-foreground">{text}</p>
      </div>
    </div>
  )
}

// SignInCard is the screen of a Recorder that isn't signed in.
function SignInCard() {
  const { t } = useTranslation("sharing")
  const [busy, setBusy] = useState(false)
  const [waiting, setWaiting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const signIn = async () => {
    setBusy(true)
    setError(null)
    try {
      const client = getDaemonClient()
      const start = await client.startCloudSignIn()
      await client.openExternal(start.url)
      setWaiting(true)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-sm">
          <Share2 className="h-4 w-4" /> {t("title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        <p>{t("signIn.text")}</p>
        <div className="flex items-center gap-3">
          <Button size="sm" disabled={busy} onClick={() => void signIn()}>
            <LogIn className="size-4" />
            {busy ? t("signIn.opening") : t("signIn.button")}
          </Button>
          {waiting && !error && (
            <span className="text-muted-foreground">{t("signIn.confirm")}</span>
          )}
        </div>
        {error && <p className="text-destructive">{error}</p>}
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

// Summary counts the VODs by where they stand, and shows hashing progress.
function Summary({ status }: { status: ShareStatus }) {
  const { t } = useTranslation("sharing", { keyPrefix: "status" })
  const c = status.counts
  const notShared = (c.not_shared ?? 0) + (c.refused ?? 0) + (c.withdrawn ?? 0)
  const prep = status.preparing
  const pct = prep.bytes > 0 ? Math.min(100, Math.round((prep.done_bytes / prep.bytes) * 100)) : 0
  const checked = status.confirmed_at ?? status.last_pass
  return (
    <SettingsRow
      label={t("label")}
      align="start"
      control={
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <Stat label={t("shared")} value={String(c.listed ?? 0)} detail={formatBytes(status.shared_bytes)} />
          <Stat label={t("checking")} value={String((c.pending ?? 0) + (c.sharing ?? 0))} />
          <Stat label={t("preparing")} value={String(c.preparing ?? 0)} />
          <Stat label={t("notShared")} value={String(notShared)} />
        </div>
      }
    >
      {prep.bytes > 0 && (
        <div className="space-y-1">
          <Progress value={pct} />
          <SettingsHint>
            {t("hashing", {
              count: prep.files,
              done: formatBytes(prep.done_bytes),
              total: formatBytes(prep.bytes),
            })}
          </SettingsHint>
        </div>
      )}
      {checked && (
        <SettingsHint>{t("lastChecked", { date: formatDate(checked, "dateTimeFull") })}</SettingsHint>
      )}
    </SettingsRow>
  )
}

function HashRateRow({
  rate,
  disabled,
  onChange,
}: {
  rate: number
  disabled: boolean
  onChange: (rate: number) => void
}) {
  const { t } = useTranslation("sharing", { keyPrefix: "hashRate" })
  const { choice, options } = hashRateOptions(rate)
  return (
    <SettingsRow
      label={t("label")}
      control={
        <Select
          value={String(choice)}
          disabled={disabled}
          onValueChange={(v) => {
            if (v == null) return
            onChange(Number(v))
          }}
        >
          <SelectTrigger className="h-9 w-48">
            <SelectValue>
              {(value: string | null) => options.find((o) => String(o.value) === value)?.label ?? value}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            {options.map((o) => (
              <SelectItem key={o.value} value={String(o.value)}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      }
    >
      <SettingsHint>{t("hint")}</SettingsHint>
    </SettingsRow>
  )
}

// ExclusionsCard lists what the user keeps out of Sharing, and adds a
// platform or a Streamer.
function ExclusionsCard({
  status,
  disabled,
  onInclude,
  onExclude,
}: {
  status: ShareStatus
  disabled: boolean
  onInclude: (e: ShareExclusion) => void
  onExclude: (e: ShareExclusion) => void
}) {
  const { t } = useTranslation("sharing", { keyPrefix: "exclusions" })
  const vods = status.vods ?? []
  const bySession = useMemo(() => {
    const m = new Map<string, ShareVOD>()
    for (const v of vods) if (v.session_id) m.set(v.session_id, v)
    return m
  }, [vods])

  // The platforms and Streamers the archive holds that aren't excluded yet.
  const platforms = useMemo(() => {
    const set = new Set<string>()
    for (const v of vods) if (v.platform) set.add(v.platform)
    for (const e of status.exclusions) if (e.kind === "platform") set.delete(e.platform)
    return [...set].sort()
  }, [vods, status.exclusions])
  const streamers = useMemo(() => {
    const seen = new Map<string, Extract<ShareExclusion, { kind: "streamer" }>>()
    for (const v of vods) {
      if (!v.platform || !v.username) continue
      const e = { kind: "streamer" as const, platform: v.platform, username: v.username }
      if (status.exclusions.some((x) => sameExclusion(x, e))) continue
      seen.set(`${v.platform}/${v.username.toLowerCase()}`, e)
    }
    return [...seen.entries()].sort(([a], [b]) => a.localeCompare(b))
  }, [vods, status.exclusions])

  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-sm">
          <EyeOff className="h-4 w-4" /> {t("title")}
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-6">
        <SettingsRow
          label={t("excluded")}
          align="start"
          control={
            status.exclusions.length === 0 ? (
              <p className="text-sm text-muted-foreground">{t("nothing")}</p>
            ) : (
              <ul className="space-y-1 text-sm">
                {status.exclusions.map((e) => (
                  <li
                    key={e.kind + (e.kind === "vod" ? e.session_id : e.platform + (e.kind === "streamer" ? e.username : ""))}
                    className="flex items-center gap-2"
                  >
                    <span className="truncate">
                      {describeExclusion(
                        e,
                        platformDisplayName,
                        e.kind === "vod" ? bySession.get(e.session_id) : undefined,
                      )}
                    </span>
                    <Button
                      size="xs"
                      variant="ghost"
                      className="ml-auto"
                      disabled={disabled}
                      onClick={() => onInclude(e)}
                    >
                      {t("shareAgain")}
                    </Button>
                  </li>
                ))}
              </ul>
            )
          }
        >
          <SettingsHint>{t("hint")}</SettingsHint>
        </SettingsRow>
        <SettingsRow
          label={t("exclude")}
          control={
            <div className="flex flex-wrap items-center gap-2">
              <Select
                value=""
                disabled={disabled || platforms.length === 0}
                onValueChange={(v) => {
                  if (v) onExclude({ kind: "platform", platform: v })
                }}
              >
                <SelectTrigger className="h-8 w-44">
                  <SelectValue placeholder={t("platform")}>{() => t("platform")}</SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {platforms.map((p) => (
                    <SelectItem key={p} value={p}>
                      {platformDisplayName(p)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select
                value=""
                disabled={disabled || streamers.length === 0}
                onValueChange={(v) => {
                  const e = streamers.find(([k]) => k === v)?.[1]
                  if (e) onExclude(e)
                }}
              >
                <SelectTrigger className="h-8 w-56">
                  <SelectValue placeholder={t("streamer")}>{() => t("streamer")}</SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {streamers.map(([k, e]) => (
                    <SelectItem key={k} value={k}>
                      {e.username} · {platformDisplayName(e.platform)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          }
        />
      </CardContent>
    </Card>
  )
}

// VODsCard lists every VOD the last pass looked at, with where it stands.
function VODsCard({
  vods,
  exclusions,
  disabled,
  onInclude,
  onExclude,
}: {
  vods: ShareVOD[]
  exclusions: ShareExclusion[]
  disabled: boolean
  onInclude: (e: ShareExclusion) => void
  onExclude: (e: ShareExclusion) => void
}) {
  const { t } = useTranslation("sharing", { keyPrefix: "vods" })
  const [filter, setFilter] = useState<Filter>("all")
  const [shown, setShown] = useState(PAGE)

  const list = useMemo(() => {
    const picked = vods.filter((v) =>
      filter === "all" ? true : filter === "shared" ? isShared(v) : !isShared(v),
    )
    return picked.sort((a, b) => (b.start ?? "").localeCompare(a.start ?? ""))
  }, [vods, filter])

  const counts = useMemo(() => {
    const shared = vods.filter(isShared).length
    return { all: vods.length, shared, not_shared: vods.length - shared }
  }, [vods])

  const filters: { value: Filter; label: string }[] = [
    { value: "all", label: t("all", { n: counts.all }) },
    { value: "shared", label: t("shared", { n: counts.shared }) },
    { value: "not_shared", label: t("notShared", { n: counts.not_shared }) },
  ]

  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="flex items-center justify-between gap-2 text-sm">
          <span>{t("title")}</span>
          <span className="flex gap-1">
            {filters.map((f) => (
              <Button
                key={f.value}
                size="xs"
                variant={filter === f.value ? "secondary" : "ghost"}
                onClick={() => {
                  setFilter(f.value)
                  setShown(PAGE)
                }}
              >
                {f.label}
              </Button>
            ))}
          </span>
        </CardTitle>
      </CardHeader>
      <CardContent>
        {list.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("empty")}</p>
        ) : (
          <>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("streamer")}</TableHead>
                  <TableHead>{t("recorded")}</TableHead>
                  <TableHead className="text-right">{t("size")}</TableHead>
                  <TableHead>{t("sharing")}</TableHead>
                  <TableHead />
                </TableRow>
              </TableHeader>
              <TableBody>
                {list.slice(0, shown).map((v) => (
                  <VODRow
                    key={v.dir}
                    vod={v}
                    exclusions={exclusions}
                    disabled={disabled}
                    onInclude={onInclude}
                    onExclude={onExclude}
                  />
                ))}
              </TableBody>
            </Table>
            {list.length > shown && (
              <div className="mt-2 flex justify-center">
                <Button size="sm" variant="ghost" onClick={() => setShown((n) => n + PAGE)}>
                  {t("more", { count: list.length - shown })}
                </Button>
              </div>
            )}
          </>
        )}
      </CardContent>
    </Card>
  )
}

function VODRow({
  vod,
  exclusions,
  disabled,
  onInclude,
  onExclude,
}: {
  vod: ShareVOD
  exclusions: ShareExclusion[]
  disabled: boolean
  onInclude: (e: ShareExclusion) => void
  onExclude: (e: ShareExclusion) => void
}) {
  const { t } = useTranslation("sharing", { keyPrefix: "vods" })
  const own: ShareExclusion | null = vod.session_id ? { kind: "vod", session_id: vod.session_id } : null
  const excludedOnItsOwn = own != null && exclusions.some((e) => sameExclusion(e, own))
  const notShared = vod.state === "not_shared" || vod.state === "refused" || vod.state === "withdrawn"
  return (
    <TableRow>
      <TableCell className="max-w-48 truncate">
        {vod.username}
        <span className="text-muted-foreground"> · {platformDisplayName(vod.platform)}</span>
      </TableCell>
      <TableCell className="whitespace-nowrap">
        {vod.start ? formatDate(vod.start, "dateTimeFull") : "—"}
      </TableCell>
      <TableCell className="text-right tabular-nums">{formatBytes(vod.size)}</TableCell>
      <TableCell className="max-w-72">
        <span className={notShared ? "text-muted-foreground" : undefined}>{stateText(vod.state)}</span>
        {notShared && vod.reason && (
          <span className="block truncate text-xs text-muted-foreground" title={reasonText(vod.reason)}>
            {reasonText(vod.reason)}
          </span>
        )}
      </TableCell>
      <TableCell className="text-right">
        {own && excludedOnItsOwn && (
          <Button size="xs" variant="ghost" disabled={disabled} onClick={() => onInclude(own)}>
            {t("shareAgain")}
          </Button>
        )}
        {own && !excludedOnItsOwn && vod.reason !== "excluded" && (
          <Button size="xs" variant="ghost" disabled={disabled} onClick={() => onExclude(own)}>
            {t("dontShare")}
          </Button>
        )}
      </TableCell>
    </TableRow>
  )
}
