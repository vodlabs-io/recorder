import { useEffect, useMemo, useState } from "react"
import {
  ChevronDown,
  ChevronsUpDown,
  ChevronUp,
  Info,
  ShieldCheck,
  Users,
} from "lucide-react"
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table"
import { Button } from "@/components/ui/button"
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
import { Card, CardContent } from "@/components/ui/card"
import { cn } from "@/lib/utils"
import { Banner } from "@/components/banner"
import { ConnectionBanner } from "@/components/connection-banner"
import { PasteCookiesDialog } from "@/components/paste-cookies-dialog"
import { GoogleSignInCard } from "@/components/google-sign-in-card"
import { appStore } from "@/state/app-state"
import { getDaemonClient, type PlatformLoginView } from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import { signInWarning } from "@/data/sign-in-warnings"
import type { GoogleSignInState } from "@shared/types"

type Row = {
  platform: string
  displayName: string
  account: PlatformLoginView | null // null = not signed in
  follows: boolean // whether Recorder can read who the user follows there
}

type SortCol = "platform" | "status" | "expires"
type SortState = { col: SortCol; dir: "asc" | "desc" }

// statusRank orders rows so the ones needing attention (expired or refused)
// surface first on an ascending status sort: needs attention < signed-out <
// active.
function statusRank(a: PlatformLoginView | null): number {
  if (!a) return 1
  return a.healthy ? 2 : 0
}

function formatExpiry(a: PlatformLoginView | null): string {
  if (!a || a.refused) return "—"
  if (!a.healthy) return "Expired"
  // No expiry date: the login lasts until the platform signs it out.
  if (!a.expiresHint) return "No set date"
  const sec = a.expiresHint - Math.floor(Date.now() / 1000)
  if (sec <= 0) return "Expiring"
  const d = Math.floor(sec / 86400)
  if (d >= 1) return `in ${d}d`
  const h = Math.floor(sec / 3600)
  if (h >= 1) return `in ${h}h`
  return `in ${Math.max(1, Math.floor(sec / 60))}m`
}

function SortHeader({
  label,
  col,
  sort,
  setSort,
  className,
}: {
  label: string
  col: SortCol
  sort: SortState
  setSort: (s: SortState) => void
  className?: string
}) {
  const active = sort.col === col
  return (
    <button
      type="button"
      className={cn(
        "inline-flex items-center gap-1 hover:text-foreground",
        active ? "text-foreground" : "text-muted-foreground",
        className,
      )}
      onClick={() =>
        setSort({
          col,
          dir: active && sort.dir === "asc" ? "desc" : "asc",
        })
      }
    >
      {label}
      {active ? (
        sort.dir === "asc" ? (
          <ChevronUp className="h-3.5 w-3.5" />
        ) : (
          <ChevronDown className="h-3.5 w-3.5" />
        )
      ) : (
        <ChevronsUpDown className="h-3.5 w-3.5 opacity-40" />
      )}
    </button>
  )
}

function StatusCell({
  account,
  displayName,
}: {
  account: PlatformLoginView | null
  displayName: string
}) {
  const { color, label } = !account
    ? { color: "bg-slate-500", label: "Not signed in" }
    : account.healthy
      ? { color: "bg-green-500", label: "Active" }
      : account.refused
        ? { color: "bg-yellow-500", label: "Account refused" }
        : { color: "bg-yellow-500", label: "Expired" }
  return (
    <div className="flex flex-col gap-1">
      <span className="flex items-center gap-2">
        <span className={cn("inline-flex h-2.5 w-2.5 rounded-full", color)} />
        <span className="text-sm">{label}</span>
      </span>
      {account?.refused && (
        <p className="max-w-xs text-xs whitespace-normal text-muted-foreground">
          {displayName} isn't showing this account any rooms on its website.
          Sign in with a different {displayName} account.
        </p>
      )}
    </div>
  )
}

export function Accounts() {
  const connection = appStore((s) => s.connection)
  const connected = connection.state === "connected"
  const accounts = appStore((s) => s.accounts)
  const platforms = appStore((s) => s.platforms)

  const [sort, setSort] = useState<SortState>({ col: "platform", dir: "asc" })
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [pastePlatform, setPastePlatform] = useState<string | null>(null)
  const [warnPlatform, setWarnPlatform] = useState<string | null>(null)
  const warning = warnPlatform ? signInWarning(warnPlatform) : null
  // The platform just signed in to, whose follows the page offers to import.
  const [offerPlatform, setOfferPlatform] = useState<string | null>(null)

  const client = getDaemonClient()
  const canWebviewLogin = client.capabilities.webviewLogin
  // Why Recorder's proxy keeps sign-in windows closed, if it does.
  const proxyRefused = appStore((s) => s.proxyWindows?.refused ?? null)
  // The Google sign-in the sign-in windows share. Read again after every
  // sign-in window, which may have kept a new one.
  const [google, setGoogle] = useState<GoogleSignInState | null>(null)
  const readGoogle = () =>
    client
      .getGoogleSignIn()
      .then(setGoogle)
      .catch(() => {})
  useEffect(() => {
    void readGoogle()
  }, [])

  // One row per login-capable platform, merged with its signed-in status.
  const rows = useMemo<Row[]>(() => {
    const byPlatform = new Map(accounts.map((a) => [a.platform, a]))
    const out = platforms
      .filter((p) => p.login)
      .map<Row>((p) => ({
        platform: p.name,
        displayName: platformDisplayName(p.name),
        account: byPlatform.get(p.name) ?? null,
        follows: p.follows != null,
      }))
    out.sort((a, b) => {
      let cmp = 0
      if (sort.col === "platform") cmp = a.displayName.localeCompare(b.displayName)
      else if (sort.col === "status")
        cmp = statusRank(a.account) - statusRank(b.account)
      else cmp = (a.account?.expiresHint ?? 0) - (b.account?.expiresHint ?? 0)
      if (cmp === 0) cmp = a.displayName.localeCompare(b.displayName)
      return sort.dir === "asc" ? cmp : -cmp
    })
    return out
  }, [accounts, platforms, sort])

  const run = async (platform: string, fn: () => Promise<unknown>) => {
    setBusy(platform)
    setError(null)
    try {
      await fn()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(null)
    }
  }

  const openSignIn = (platform: string) =>
    run(platform, async () => {
      if (await client.platformLogin(platform)) setOfferPlatform(platform)
    }).then(readGoogle)
  // A platform with a sign-in warning shows it first; Continue opens sign-in.
  const signIn = (platform: string) =>
    signInWarning(platform) ? setWarnPlatform(platform) : openSignIn(platform)
  const signOut = (platform: string) =>
    run(platform, () => client.signOutPlatform(platform))
  const importFollows = (platform: string) => {
    setOfferPlatform(null)
    appStore.getState().openImportFollows(platform)
  }
  // Once the new login shows up as one that works.
  const offer = rows.find((r) => r.platform === offerPlatform && r.follows && r.account?.healthy)

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <div className="flex items-start gap-2">
          <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
          <p className="text-sm text-muted-foreground">
            Sign in to streaming platforms to record private, 18+ live streams, 
            and high-quality live streams. Some platforms require a login to 
            monitor and record (all streamers are restricted until you sign in). 
            Your logins stay on this device and are never uploaded to vodlabs.
          </p>
        </div>

        {!canWebviewLogin && (
          <div className="flex items-start gap-2 rounded-md border border-border bg-muted/40 p-3">
            <Info className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
            <div className="text-sm text-muted-foreground">
              <p>
                This recorder runs without the desktop app (in Docker, say), so
                logins are added by pasting a cookie header from a browser where
                you are signed in. They are not renewed for you — re-paste one
                when it expires. Its status stays unknown until then.
              </p>
              <p className="mt-1">
                Age-restricted TikTok rooms also need the desktop app, and are
                skipped here. Everything else records normally.
              </p>
            </div>
          </div>
        )}

        {canWebviewLogin && proxyRefused && (
          <div className="flex items-start gap-2 rounded-md border border-border bg-muted/40 p-3">
            <Info className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
            <p className="text-sm text-muted-foreground">
              {proxyRefused}
              {/[.!?]$/.test(proxyRefused) ? "" : "."} Saved logins aren't renewed meanwhile.
            </p>
          </div>
        )}

        {offer && (
          <Banner
            tone="info"
            icon={Users}
            action={
              <div className="flex gap-2">
                <Button size="sm" variant="ghost" onClick={() => setOfferPlatform(null)}>
                  Not now
                </Button>
                <Button size="sm" onClick={() => importFollows(offer.platform)}>
                  Import follows
                </Button>
              </div>
            }
          >
            You're signed in to {offer.displayName}. You can add the streamers you follow there in
            one go.
          </Banner>
        )}

        {error && <p className="text-xs text-destructive">{error}</p>}

        <Card>
          <CardContent className="p-0">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>
                    <SortHeader label="Platform" col="platform" sort={sort} setSort={setSort} />
                  </TableHead>
                  <TableHead>Account</TableHead>
                  <TableHead>
                    <SortHeader label="Status" col="status" sort={sort} setSort={setSort} />
                  </TableHead>
                  <TableHead>
                    <SortHeader label="Login expires" col="expires" sort={sort} setSort={setSort} />
                  </TableHead>
                  <TableHead className="text-right">Actions</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.length === 0 ? (
                  <TableRow>
                    <TableCell colSpan={5} className="text-center text-sm text-muted-foreground">
                      {connected
                        ? "No platforms support login yet."
                        : "Daemon not connected."}
                    </TableCell>
                  </TableRow>
                ) : (
                  rows.map((row) => {
                    const signedIn = row.account !== null
                    const rowBusy = busy === row.platform
                    return (
                      <TableRow key={row.platform}>
                        <TableCell className="font-medium">{row.displayName}</TableCell>
                        <TableCell className="text-sm text-muted-foreground">
                          {row.account?.account || (signedIn ? "signed in" : "—")}
                        </TableCell>
                        <TableCell>
                          <StatusCell account={row.account} displayName={row.displayName} />
                        </TableCell>
                        <TableCell
                          className="text-sm tabular-nums"
                          title={
                            row.account?.healthy && !row.account.expiresHint
                              ? "This login has no expiry date. It lasts until the platform signs you out."
                              : undefined
                          }
                        >
                          {formatExpiry(row.account)}
                        </TableCell>
                        <TableCell className="text-right">
                          <div className="flex justify-end gap-2">
                            {!signedIn ? (
                              <>
                                {canWebviewLogin && (
                                  <Button
                                    size="sm"
                                    disabled={rowBusy || !connected}
                                    onClick={() => signIn(row.platform)}
                                  >
                                    {rowBusy ? "Opening…" : "Sign in"}
                                  </Button>
                                )}
                                <Button
                                  size="sm"
                                  variant={canWebviewLogin ? "outline" : "default"}
                                  disabled={rowBusy || !connected}
                                  onClick={() => setPastePlatform(row.platform)}
                                >
                                  {canWebviewLogin ? "Paste cookies" : "Add cookies"}
                                </Button>
                              </>
                            ) : (
                              <>
                                {row.follows && row.account?.healthy && (
                                  <Button
                                    size="sm"
                                    variant="outline"
                                    disabled={rowBusy || !connected}
                                    onClick={() => importFollows(row.platform)}
                                  >
                                    Import follows
                                  </Button>
                                )}
                                {row.account && !row.account.healthy && canWebviewLogin && (
                                  <Button
                                    size="sm"
                                    disabled={rowBusy || !connected}
                                    onClick={() => signIn(row.platform)}
                                  >
                                    {rowBusy
                                      ? "Opening…"
                                      : row.account.refused
                                        ? "Use another account"
                                        : "Sign in again"}
                                  </Button>
                                )}
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={rowBusy || !connected}
                                  onClick={() => signOut(row.platform)}
                                >
                                  {rowBusy ? "…" : "Sign out"}
                                </Button>
                              </>
                            )}
                          </div>
                        </TableCell>
                      </TableRow>
                    )
                  })
                )}
              </TableBody>
            </Table>
          </CardContent>
        </Card>

        {canWebviewLogin && google?.supported && (
          <GoogleSignInCard state={google} onChange={setGoogle} />
        )}
      </div>

      <AlertDialog
        open={warning !== null}
        onOpenChange={(open) => {
          if (!open) setWarnPlatform(null)
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{warning?.title}</AlertDialogTitle>
            <AlertDialogDescription>{warning?.body}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                const platform = warnPlatform
                setWarnPlatform(null)
                if (platform) void openSignIn(platform)
              }}
            >
              Continue
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <PasteCookiesDialog
        platform={pastePlatform}
        open={pastePlatform !== null}
        onOpenChange={(open) => {
          if (!open) setPastePlatform(null)
        }}
        onSaved={setOfferPlatform}
      />
    </>
  )
}

export default Accounts
