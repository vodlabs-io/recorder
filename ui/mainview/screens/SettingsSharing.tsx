import { useMemo, useState, type ReactNode } from "react"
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
  uploadRateOptions,
  reasonText,
  sameExclusion,
  stateText,
} from "@/lib/sharing"
import { getDaemonClient, type ShareExclusion, type ShareStatus, type ShareVOD } from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { formatBytes } from "@/lib/utils"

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
          <Notice title="Nothing is being shared" text={blocked} />
        )}
        {status?.last_error && status.enabled && !blocked && (
          <Notice title="Sharing couldn't reach VodLabs" text={status.last_error} />
        )}

        <Card className="w-full">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm">
              <Share2 className="h-4 w-4" /> Sharing
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-6">
            <SettingsRow
              label="Share my VODs"
              align="start"
              control={
                <div className="flex items-center gap-3">
                  <Switch
                    checked={status?.enabled ?? false}
                    disabled={!connected || !status || busy}
                    onCheckedChange={(v) => void change(() => client.setSharing({ enabled: v === true }))}
                  />
                  <span className="text-sm text-muted-foreground">
                    {status?.enabled ? "On" : "Off"} · signed in as {account.email ?? "your account"}
                  </span>
                </div>
              }
            >
              <SettingsHint>
                Lists your VODs on vod.garden, so people who missed a stream can find them; while
                Sharing is a closed test, only VodLabs staff see the listings. For each VOD it sends
                the Streamer, the title, the times, file sizes and hashes, a poster and a storyboard.
                When someone downloads one of your VODs, its video goes up to VodLabs' download
                cache piece by piece, at the upload speed below; nobody connects to this computer.
                Your folder names and paths, your logs and your platform logins are never sent, and
                VODs of paid, age-gated or adult streams aren't shared.{" "}
                <button
                  className="underline underline-offset-2"
                  onClick={() => void client.openExternal(DATA_DOC_URL)}
                >
                  What's sent
                </button>
              </SettingsHint>
            </SettingsRow>

            {status && <Summary status={status} />}

            {status && (
              <RateRow
                label="Hashing speed"
                {...hashRateOptions(status.hash_rate)}
                disabled={!connected || busy}
                onChange={(r) => void change(() => client.setSharing({ hash_rate: r }))}
              >
                How fast VOD files are read to hash them before they're shared. Slower leaves more of a
                disk or NAS for recording.
              </RateRow>
            )}

            {status && (
              <RateRow
                label="Upload speed"
                {...uploadRateOptions(status.uploads?.rate ?? 0)}
                disabled={!connected || busy}
                onChange={(r) => void change(() => client.setSharing({ upload_rate: r }))}
              >
                How fast pieces of your VODs go up to the download cache when someone downloads them.
                Slower leaves more of your connection for recording. On the default, the pieces a viewer
                waits on after their first few seeks go up to four times faster, for a few seconds.
              </RateRow>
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
          <Share2 className="h-4 w-4" /> Sharing
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        <p>
          Sign in to a VodLabs account to share your VODs on vod.garden. Signing in only lets this
          Recorder share: nothing reaches it from the account, and Sharing stays off until you turn
          it on here.
        </p>
        <div className="flex items-center gap-3">
          <Button size="sm" disabled={busy} onClick={() => void signIn()}>
            <LogIn className="size-4" />
            {busy ? "Opening browser…" : "Sign in to VodLabs"}
          </Button>
          {waiting && !error && (
            <span className="text-muted-foreground">Confirm in your browser to finish.</span>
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
  const c = status.counts
  const notShared = (c.not_shared ?? 0) + (c.refused ?? 0) + (c.withdrawn ?? 0)
  const prep = status.preparing
  const pct = prep.bytes > 0 ? Math.min(100, Math.round((prep.done_bytes / prep.bytes) * 100)) : 0
  const checked = status.confirmed_at ?? status.last_pass
  const up = status.uploads
  return (
    <SettingsRow
      label="Status"
      align="start"
      control={
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <Stat label="Shared" value={String(c.listed ?? 0)} detail={formatBytes(status.shared_bytes)} />
          <Stat label="Being checked" value={String((c.pending ?? 0) + (c.sharing ?? 0))} />
          <Stat label="Preparing" value={String(c.preparing ?? 0)} />
          <Stat label="Not shared" value={String(notShared)} />
        </div>
      }
    >
      {prep.bytes > 0 && (
        <div className="space-y-1">
          <Progress value={pct} />
          <SettingsHint>
            Hashing {prep.files} {prep.files === 1 ? "file" : "files"}: {formatBytes(prep.done_bytes)} of{" "}
            {formatBytes(prep.bytes)}
          </SettingsHint>
        </div>
      )}
      {up && (up.uploaded_today > 0 || up.active > 0) && (
        <SettingsHint>
          Sent for downloads today: {formatBytes(up.uploaded_today)}
          {up.active > 0 ? ` (sending ${up.active} ${up.active === 1 ? "piece" : "pieces"} now)` : ""}
        </SettingsHint>
      )}
      {checked && (
        <SettingsHint>Last checked {new Date(checked).toLocaleString()}</SettingsHint>
      )}
    </SettingsRow>
  )
}

function RateRow({
  label,
  choice,
  options,
  disabled,
  onChange,
  children,
}: {
  label: string
  choice: number
  options: { value: number; label: string }[]
  disabled: boolean
  onChange: (rate: number) => void
  children: ReactNode
}) {
  return (
    <SettingsRow
      label={label}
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
      <SettingsHint>{children}</SettingsHint>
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
          <EyeOff className="h-4 w-4" /> Kept out of Sharing
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-6">
        <SettingsRow
          label="Excluded"
          align="start"
          control={
            status.exclusions.length === 0 ? (
              <p className="text-sm text-muted-foreground">Nothing yet</p>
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
                      Share again
                    </Button>
                  </li>
                ))}
              </ul>
            )
          }
        >
          <SettingsHint>
            Excluding a platform or Streamer keeps out their future VODs too. A VOD that was shared
            is withdrawn from vod.garden.
          </SettingsHint>
        </SettingsRow>
        <SettingsRow
          label="Exclude"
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
                  <SelectValue placeholder="A platform…">{() => "A platform…"}</SelectValue>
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
                  <SelectValue placeholder="A Streamer…">{() => "A Streamer…"}</SelectValue>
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
    { value: "all", label: `All (${counts.all})` },
    { value: "shared", label: `Shared (${counts.shared})` },
    { value: "not_shared", label: `Not shared (${counts.not_shared})` },
  ]

  return (
    <Card className="w-full">
      <CardHeader>
        <CardTitle className="flex items-center justify-between gap-2 text-sm">
          <span>Your VODs</span>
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
          <p className="text-sm text-muted-foreground">No VODs here.</p>
        ) : (
          <>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Streamer</TableHead>
                  <TableHead>Recorded</TableHead>
                  <TableHead className="text-right">Size</TableHead>
                  <TableHead>Sharing</TableHead>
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
                  Show more ({list.length - shown} left)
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
        {vod.start ? new Date(vod.start).toLocaleString() : "—"}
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
            Share again
          </Button>
        )}
        {own && !excludedOnItsOwn && vod.reason !== "excluded" && (
          <Button size="xs" variant="ghost" disabled={disabled} onClick={() => onExclude(own)}>
            Don't share
          </Button>
        )}
      </TableCell>
    </TableRow>
  )
}
