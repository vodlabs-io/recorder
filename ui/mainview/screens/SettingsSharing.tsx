import { useMemo, useState, type ReactNode } from "react"
import { Link } from "react-router-dom"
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
import { ConnectionBanner } from "@/components/connection-banner"
import { SettingsHint, SettingsRow } from "@/components/settings-row"
import { appStore } from "@/state/app-state"
import { useCloudAccount, useShareStatus } from "@/state/sharing"
import {
  blockedText,
  describeExclusion,
  hashRateOptions,
  sameExclusion,
  type ShareFilter,
  uploadRateOptions,
} from "@/lib/sharing"
import { getDaemonClient, type ShareExclusion, type ShareStatus } from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { formatBytes } from "@/lib/utils"

// How Sharing works: what is shared, what is sent, and how to keep VODs out.
const SHARING_DOC_URL = "https://vodlabs.io/docs/sharing/"

// archiveLink opens the VOD Archive on the VODs a filter matches.
function archiveLink(filter: ShareFilter): string {
  return `/vods?sharing=${encodeURIComponent(filter)}`
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// Settings › Sharing: the switch, how many VODs are shared, how fast, and the
// streamers and platforms kept out. Single VODs are looked up, kept out and
// shared again in the VOD Archive, which the counts open.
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
                Lists your VODs on vod.garden, where people who missed a stream can watch and
                download them. A video is uploaded only when someone asks for it.{" "}
                <button
                  className="underline underline-offset-2"
                  onClick={() => void client.openExternal(SHARING_DOC_URL)}
                >
                  Learn more
                </button>
              </SettingsHint>
            </SettingsRow>

            {status?.enabled && <Summary status={status} />}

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
                How fast your VODs go up when someone downloads them. Slower leaves more of your
                connection for recording.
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

// Stat is one count; it opens the VOD Archive on the VODs it counts.
function Stat({
  label,
  count,
  detail,
  filter,
}: {
  label: string
  count: number
  detail?: string
  filter: ShareFilter
}) {
  const value = (
    <>
      <div className="text-xs text-muted-foreground">{label}</div>
      <div className="truncate font-medium tabular-nums">
        <span className={count > 0 ? "underline decoration-dotted underline-offset-4" : undefined}>
          {count.toLocaleString()}
        </span>
        {detail && <span className="font-normal text-muted-foreground"> · {detail}</span>}
      </div>
    </>
  )
  if (count === 0) return <div className="min-w-0">{value}</div>
  return (
    <Link className="min-w-0 hover:opacity-80" to={archiveLink(filter)} title="Show in the VOD Archive">
      {value}
    </Link>
  )
}

// Summary counts the VODs by where they stand, and shows hashing progress.
function Summary({ status }: { status: ShareStatus }) {
  const c = status.counts
  const inProgress = (c.preparing ?? 0) + (c.sharing ?? 0) + (c.pending ?? 0)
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
        <div className="grid grid-cols-3 gap-3">
          <Stat
            label="Shared"
            count={c.listed ?? 0}
            detail={status.shared_bytes > 0 ? formatBytes(status.shared_bytes) : undefined}
            filter="shared"
          />
          <Stat label="In progress" count={inProgress} filter="progress" />
          <Stat label="Not shared" count={notShared} filter="not_shared" />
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

// ExclusionsCard lists the platforms and streamers kept out of Sharing, their
// future VODs included, and adds one. Single VODs are only counted here.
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
  const rules = status.exclusions.filter((e) => e.kind !== "vod")
  const single = status.exclusions.length - rules.length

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
            rules.length === 0 ? (
              <p className="pt-1.5 text-sm text-muted-foreground">No streamers or platforms</p>
            ) : (
              <ul className="space-y-1 text-sm">
                {rules.map((e) => (
                  <li
                    key={e.platform + (e.kind === "streamer" ? `/${e.username}` : "")}
                    className="flex items-center gap-2"
                  >
                    <span className="truncate">{describeExclusion(e, platformDisplayName)}</span>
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
          {single > 0 && (
            <SettingsHint>
              And {single.toLocaleString()} single {single === 1 ? "VOD" : "VODs"}.{" "}
              <Link className="underline underline-offset-2" to={archiveLink("not_shared:excluded")}>
                Show excluded VODs
              </Link>
            </SettingsHint>
          )}
          <SettingsHint>
            Covers future VODs too. To keep out a single VOD, use its menu in the{" "}
            <Link className="underline underline-offset-2" to="/vods">
              VOD Archive
            </Link>
            .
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
