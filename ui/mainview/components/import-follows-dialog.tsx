import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react"
import { Loader2 } from "lucide-react"
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { STATUS_BADGE_CLASSES } from "@/components/ui/status-indicator"
import { TagPicker } from "@/components/tags/tag-picker"
import { signInWarning } from "@/data/sign-in-warnings"
import { platformDisplayName } from "@/data/supported-platforms"
import { getDaemonClient, type AddStreamersResult, type FollowedAccount } from "@/lib/daemon"
import {
  arrangeFollows,
  followSorts,
  freeSlots,
  nextPicks,
  preselected,
  type FollowSort,
  type ReadEnd,
} from "@/lib/follows"
import { cn } from "@/lib/utils"
import { appStore } from "@/state/app-state"
import { useFollowList } from "@/state/use-follow-list"
import { useTags } from "@/state/use-tags"
import { streamerInitials } from "@shared/streamer-label"

// ROWS_AT_ONCE bounds the rows drawn: more follow as the list is scrolled.
const ROWS_AT_ONCE = 200

// ImportFollowsDialog adds streamers from the accounts the user follows on a
// platform they are signed in to. The Accounts page and Add Streamer open it
// through the store.
export function ImportFollowsDialog() {
  const request = appStore((s) => s.importFollows)
  // Kept while the dialog closes, so it doesn't empty on the way out.
  const [shown, setShown] = useState(request)
  if (request && request !== shown) setShown(request)

  return (
    <Dialog
      open={request !== null}
      onOpenChange={(open) => {
        if (!open) appStore.getState().closeImportFollows()
      }}
      onOpenChangeComplete={(open) => {
        if (!open) setShown(null)
      }}
    >
      <DialogContent className="max-h-[calc(100vh-2rem)] grid-rows-[auto_1fr_auto] sm:max-w-2xl">
        {shown && <ImportFollows key={shown.platform} {...shown} />}
      </DialogContent>
    </Dialog>
  )
}

function ImportFollows({ platform, tags: startTags }: { platform: string; tags: string[] }) {
  const name = platformDisplayName(platform)
  const streamers = appStore((s) => s.streamers)
  const limits = appStore((s) => s.daemon.service?.limits ?? null)
  const { supported: tagsSupported } = useTags()
  const { list, end, readOn } = useFollowList(platform)

  const [chosen, setChosen] = useState<ReadonlySet<string>>(new Set())
  // Whether the selection is the user's own, or already started for them.
  const settled = useRef(false)
  const [query, setQuery] = useState("")
  const [liveOnly, setLiveOnly] = useState(false)
  const [chosenSort, setChosenSort] = useState<FollowSort | null>(null)
  const [tags, setTags] = useState<string[]>(startTags)
  const [record, setRecord] = useState(true)
  const [adding, setAdding] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [results, setResults] = useState<AddStreamersResult["results"] | null>(null)

  const tracked = useMemo(
    () =>
      new Set(
        streamers.filter((s) => s.platform === platform).map((s) => s.username.toLowerCase()),
      ),
    [streamers, platform],
  )
  // Someone can be added elsewhere while picked here.
  const picked = useMemo(
    () => new Set([...chosen].filter((u) => !tracked.has(u))),
    [chosen, tracked],
  )
  const free = freeSlots(limits, streamers.length)
  const left = free === null ? null : free - picked.size
  const full = left !== null && left <= 0

  const anyLive = useMemo(() => list.accounts.some((a) => a.live), [list])
  const sorts = followSorts(anyLive)
  const sort = sorts.find((s) => s === chosenSort) ?? sorts[0]
  const shown = useMemo(
    () => arrangeFollows(list.accounts, { query, liveOnly: liveOnly && anyLive, sort }),
    [list, query, liveOnly, anyLive, sort],
  )
  const next = nextPicks(shown, picked, tracked, free)
  const openCount = shown.filter((a) => !tracked.has(a.username) && !picked.has(a.username)).length

  useEffect(() => {
    if (end?.state !== "done" || settled.current) return
    settled.current = true
    setChosen(new Set(preselected(platform, list.accounts, tracked, free)))
  }, [end, platform, list, tracked, free])

  const toggle = useCallback((username: string) => {
    settled.current = true
    setChosen((c) => {
      const now = new Set(c)
      if (!now.delete(username)) now.add(username)
      return now
    })
  }, [])
  function pickNext() {
    settled.current = true
    setChosen(new Set([...picked, ...next]))
  }
  function clear() {
    settled.current = true
    setChosen(new Set())
  }

  async function add() {
    setAdding(true)
    setError(null)
    try {
      const res = await getDaemonClient().addStreamers({
        streamers: list.accounts
          .filter((a) => picked.has(a.username))
          .map((a) => ({ platform, username: a.username })),
        tags: tagsSupported && tags.length > 0 ? tags : undefined,
        record_off: record ? undefined : true,
      })
      setResults(res.results)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setAdding(false)
    }
  }

  if (results) return <Added results={results} />

  const slotsLink = (label: string) => (
    <button
      type="button"
      className="underline underline-offset-3 hover:text-foreground"
      onClick={() => appStore.getState().showLongestOffline()}
    >
      {label}
    </button>
  )

  return (
    <>
      <DialogHeader>
        <div className="flex items-baseline justify-between gap-4 pr-8">
          <DialogTitle>Import from {name}</DialogTitle>
          {free !== null && limits && (
            <span className="text-sm tabular-nums">
              {free} of {limits.streamers} slots free
            </span>
          )}
        </div>
        <DialogDescription>
          Add the streamers you follow on {name}. Your list is read on this device and isn't
          stored or sent to VodLabs.
          {limits && limits.network_used > 0 && limits.available < limits.streamers && (
            <> {limits.network_used} slots are used by another recorder on your network.</>
          )}
        </DialogDescription>
      </DialogHeader>

      <div className="-mx-1 flex min-h-0 flex-col gap-3 overflow-y-auto px-1">
        {list.accounts.length > 0 ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <Input
                className="min-w-40 flex-1"
                placeholder={`Search ${plural(list.accounts.length, "account")}`}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              {anyLive && (
                <label className="flex items-center gap-2 text-sm">
                  <Checkbox checked={liveOnly} onCheckedChange={(v) => setLiveOnly(v === true)} />
                  Live only
                </label>
              )}
              <Select value={sort} onValueChange={(v) => setChosenSort(v)}>
                <SelectTrigger aria-label="Sort by" className="w-40">
                  <SelectValue>{(v: FollowSort) => sortLabel(v, name)}</SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {sorts.map((v) => (
                    <SelectItem key={v} value={v}>
                      {sortLabel(v, name)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <AccountList
              accounts={shown}
              picked={picked}
              tracked={tracked}
              full={full}
              onToggle={toggle}
            />
            <ReadStatus end={end} read={list.accounts.length} onReadOn={readOn} />

            <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
              {tagsSupported && <TagPicker value={tags} onChange={setTags} />}
              <label className="flex items-center gap-2 text-sm">
                <Checkbox checked={record} onCheckedChange={(v) => setRecord(v === true)} />
                Record automatically
              </label>
              {!record && (
                <span className="text-xs text-muted-foreground">
                  They're still watched, so each still uses a slot.
                </span>
              )}
            </div>
          </>
        ) : (
          <Nothing
            platform={platform}
            name={name}
            end={end}
            skipped={list.skipped}
            onRetry={readOn}
          />
        )}
        {error && <p className="text-sm text-destructive">{error}</p>}
      </div>

      <DialogFooter className="sm:items-center">
        {/* Above the buttons where the footer stacks, bottom up. */}
        <div className="order-last mr-auto flex flex-col gap-0.5 text-xs text-muted-foreground sm:order-none">
          {list.accounts.length > 0 && (
            <>
              <span className="text-sm text-foreground tabular-nums">
                {picked.size} selected
                {left !== null && `, ${plural(Math.max(0, left), "slot")} left`}
              </span>
              {left !== null && left < 0 ? (
                <span>Unselect {-left} to make them fit.</span>
              ) : free === 0 ? (
                <span>
                  Every slot is used. {slotsLink("Remove a streamer")} you no longer need first.
                </span>
              ) : full && openCount > 0 ? (
                <span>
                  All {free} free slots are used. Unselect one, or{" "}
                  {slotsLink("remove a streamer")} you no longer need.
                </span>
              ) : null}
              {limits?.new_today !== undefined && picked.size > limits.new_today && (
                <span>
                  {limits.new_today > 0
                    ? `Up to ${plural(limits.new_today, "streamer")} new to VodLabs can start today. Any others start tomorrow.`
                    : "Streamers new to VodLabs start tomorrow: today's are used up."}
                </span>
              )}
            </>
          )}
        </div>
        {picked.size > 0 && (
          <Button variant="ghost" disabled={adding} onClick={clear}>
            Clear
          </Button>
        )}
        {next.length > 0 && (
          <Button variant="outline" disabled={adding} onClick={pickNext}>
            {next.length === openCount
              ? "Select all"
              : picked.size === 0
                ? `Select first ${next.length}`
                : `Select ${next.length} more`}
          </Button>
        )}
        <DialogClose render={<Button variant="outline">Cancel</Button>} />
        <Button
          disabled={adding || picked.size === 0 || (left !== null && left < 0)}
          onClick={() => void add()}
        >
          {adding ? "Adding…" : picked.size > 0 ? `Add ${picked.size}` : "Add"}
        </Button>
      </DialogFooter>
    </>
  )
}

function plural(n: number, noun: string): string {
  return `${n.toLocaleString("en-US")} ${noun}${n === 1 ? "" : "s"}`
}

function sortLabel(sort: FollowSort, platform: string): string {
  switch (sort) {
    case "live":
      return "Live now first"
    case "platform":
      return `${platform} order`
    case "name":
      return "Name"
  }
}

// AccountList draws the accounts ROWS_AT_ONCE at a time, going on as the end
// comes into view.
function AccountList({
  accounts,
  picked,
  tracked,
  full,
  onToggle,
}: {
  accounts: FollowedAccount[]
  picked: ReadonlySet<string>
  tracked: ReadonlySet<string>
  full: boolean
  onToggle: (username: string) => void
}) {
  const [rows, setRows] = useState(ROWS_AT_ONCE)
  const box = useRef<HTMLDivElement>(null)
  const more = useRef<HTMLDivElement>(null)
  const hidden = accounts.length - rows

  useEffect(() => {
    if (hidden <= 0 || !more.current) return
    const seen = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) setRows((r) => r + ROWS_AT_ONCE)
      },
      { root: box.current, rootMargin: "400px" },
    )
    seen.observe(more.current)
    return () => seen.disconnect()
  }, [hidden])

  return (
    <div ref={box} className="h-80 min-h-40 shrink overflow-y-auto rounded-md border">
      {accounts.length === 0 && (
        <p className="px-3 py-6 text-center text-sm text-muted-foreground">No one matches.</p>
      )}
      {accounts.slice(0, rows).map((a) => (
        <AccountRow
          key={a.username}
          account={a}
          state={
            tracked.has(a.username) ? "tracked" : picked.has(a.username) ? "picked" : full ? "full" : "open"
          }
          onToggle={onToggle}
        />
      ))}
      {hidden > 0 && <div ref={more} className="h-8" />}
    </div>
  )
}

const AccountRow = memo(function AccountRow({
  account,
  state,
  onToggle,
}: {
  account: FollowedAccount
  // "full" is one there is no slot for.
  state: "open" | "picked" | "full" | "tracked"
  onToggle: (username: string) => void
}) {
  const label = account.name || account.username
  const off = state === "full" || state === "tracked"
  return (
    <label
      className={cn(
        "flex items-center gap-3 px-3 py-1.5 text-sm",
        off ? "text-muted-foreground" : "hover:bg-muted/50",
      )}
    >
      <Checkbox
        checked={state === "picked" || state === "tracked"}
        disabled={off}
        onCheckedChange={() => onToggle(account.username)}
      />
      <Avatar size="sm">
        {account.avatar && (
          <AvatarImage src={account.avatar} alt="" loading="lazy" referrerPolicy="no-referrer" />
        )}
        <AvatarFallback>{streamerInitials(label)}</AvatarFallback>
      </Avatar>
      {/* bdi keeps an RTL name from reordering what is drawn after it. */}
      <span className="min-w-0 flex-1 truncate">
        <bdi>{label}</bdi>
        {label.toLowerCase() !== account.username && (
          <span className="ml-2 text-xs text-muted-foreground">{account.username}</span>
        )}
      </span>
      {account.live && <Badge className={STATUS_BADGE_CLASSES.info}>Live</Badge>}
      {state === "tracked" && <span className="text-xs">Already added</span>}
    </label>
  )
})

// ReadStatus says how much of the list has been read, until all of it has.
function ReadStatus({
  end,
  read,
  onReadOn,
}: {
  end: ReadEnd | null
  read: number
  onReadOn: () => void
}) {
  if (end?.state === "done") return null
  return (
    <div className="flex min-h-7 items-center gap-3 text-xs text-muted-foreground">
      {!end ? (
        <>
          <Loader2 className="size-3.5 animate-spin" />
          Reading the list… {read.toLocaleString("en-US")} so far
        </>
      ) : end.state === "paused" ? (
        <>
          <span>These are the first {read.toLocaleString("en-US")}.</span>
          <Button size="sm" variant="outline" onClick={onReadOn}>
            Load more
          </Button>
        </>
      ) : (
        <>
          <span>Couldn't read the rest. {end.message}</span>
          <Button size="sm" variant="outline" onClick={onReadOn}>
            Try again
          </Button>
        </>
      )}
    </div>
  )
}

// Nothing stands in for the list while there is no one on it.
function Nothing({
  platform,
  name,
  end,
  skipped,
  onRetry,
}: {
  platform: string
  name: string
  end: ReadEnd | null
  skipped: number
  onRetry: () => void
}) {
  let body: ReactNode
  if (!end) {
    body = (
      <span className="flex items-center gap-2">
        <Loader2 className="size-4 animate-spin" />
        Reading who you follow…
      </span>
    )
  } else if (end.state === "failed") {
    body = (
      <>
        <span>{end.message}</span>
        {end.code === "sign_in_needed" ? (
          <SignIn platform={platform} name={name} onSignedIn={onRetry} />
        ) : (
          <Button size="sm" variant="outline" onClick={onRetry}>
            Try again
          </Button>
        )}
      </>
    )
  } else if (skipped > 0) {
    body = `None of the accounts you follow on ${name} can be recorded.`
  } else {
    body = `You don't follow anyone on ${name} yet.`
  }
  return (
    <div className="flex h-80 min-h-40 shrink flex-col items-center justify-center gap-3 rounded-md border px-6 text-center text-sm text-muted-foreground">
      {body}
    </div>
  )
}

// SignIn opens the platform's sign-in window, always on its login page: the
// platform turned the stored login away, however good it looks on Accounts.
// Accounts does it instead where there is no such window, or something to read
// before signing in.
function SignIn({
  platform,
  name,
  onSignedIn,
}: {
  platform: string
  name: string
  onSignedIn: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const client = getDaemonClient()
  if (!client.capabilities.webviewLogin || signInWarning(platform)) {
    return (
      <Button
        size="sm"
        variant="outline"
        onClick={() => {
          appStore.getState().closeImportFollows()
          window.location.hash = "#/accounts"
        }}
      >
        Open Accounts
      </Button>
    )
  }
  async function signIn() {
    setBusy(true)
    setError(null)
    try {
      if (await client.platformLogin(platform, { fresh: true })) onSignedIn()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <Button size="sm" variant="outline" disabled={busy} onClick={signIn}>
        {busy ? "Waiting for sign-in…" : `Sign in to ${name}`}
      </Button>
      {error && <span className="text-destructive">{error}</span>}
    </>
  )
}

// Added says what became of the streamers.
function Added({ results }: { results: AddStreamersResult["results"] }) {
  const added = results.filter((r) => r.result === "added").length
  const already = results.filter((r) => r.result === "already_added").length
  const refused = results.filter((r) => r.result === "refused")
  return (
    <>
      <DialogHeader>
        <DialogTitle>
          {added > 0 ? `Added ${plural(added, "streamer")}` : "No one was added"}
        </DialogTitle>
        {added > 0 && (
          <DialogDescription>
            Their first check can take up to 10 minutes. From then on they work like any other
            streamer on your Dashboard.
          </DialogDescription>
        )}
      </DialogHeader>
      <div className="min-h-0 space-y-2 overflow-y-auto text-sm">
        {already > 0 && (
          <p className="text-muted-foreground">
            {already === 1 ? "1 was" : `${already.toLocaleString("en-US")} were`} already in your
            list.
          </p>
        )}
        {refused.length > 0 && (
          <ul className="space-y-1">
            {refused.map((r) => (
              <li key={r.username}>
                <bdi>{r.username}</bdi>
                <span className="text-muted-foreground">: {r.message}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
      <DialogFooter>
        <DialogClose render={<Button>Done</Button>} />
      </DialogFooter>
    </>
  )
}
