import { useCallback, useEffect, useRef, useState, type ClipboardEvent } from "react"
import { Network } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Switch } from "@/components/ui/switch"
import { ConnectionBanner } from "@/components/connection-banner"
import { SettingsHint, SettingsRow } from "@/components/settings-row"
import {
  getDaemonClient,
  type ProxyField,
  type ProxySaveResult,
  type ProxySettings,
  type ProxyState,
  type ProxyStatus,
  type ProxyTestResult,
  type ProxyWindows,
} from "@/lib/daemon"
import { formEdited, formFrom, nextForm, type ProxyForm } from "@/lib/proxy-form"
import { looksLikeProxyLink, parseProxyLink } from "@/lib/proxy-link"
import { appStore } from "@/state/app-state"

const DOCS_URL = "https://github.com/vodlabs-io/recorder/blob/main/docs/configuration.md#proxy"

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

const STEP: Record<string, string> = {
  credentials: "Reading the saved username and password",
  server: "Reaching the proxy",
  socks: "Talking to it as a SOCKS5 proxy",
  login: "Signing in",
  connect: "Connecting through it",
  tls: "A secure connection through it",
}

function clock(unix?: number): string {
  return unix ? new Date(unix * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }) : ""
}

// Settings › Network: Recorder's own SOCKS5 proxy. Everything goes to this
// machine's daemon, which keeps the username and password in the computer's
// credential store and never hands the password back.
export default function SettingsNetwork() {
  const client = getDaemonClient()
  const connected = appStore((s) => s.connection.state === "connected")
  const liveStatus = appStore((s) => s.daemon.proxy)
  const proxyWindows = appStore((s) => s.proxyWindows)
  const [saved, setSaved] = useState<ProxyState | null>(null)
  const [form, setForm] = useState<ProxyForm | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<{ field?: ProxyField; message: string } | null>(null)
  const [test, setTest] = useState<ProxyTestResult | "running" | null>(null)
  const savedRef = useRef(saved)
  useEffect(() => {
    savedRef.current = saved
  }, [saved])

  const load = useCallback(async () => {
    try {
      const s = await client.getProxy()
      const prev = savedRef.current
      setSaved(s)
      setForm((f) => nextForm(f, prev, s))
    } catch (err) {
      setError({ message: errorText(err) })
    }
  }, [client])

  // Read on opening, and again each time the daemon saves the setting, such
  // as one changed with `vod proxy` while this page is open.
  const settingRev = liveStatus?.setting_rev
  useEffect(() => {
    if (connected && client.capabilities.proxySettings) void load()
  }, [connected, client, load, settingRev])

  if (!client.capabilities.proxySettings) {
    return (
      <div className="mx-auto my-4 flex w-full max-w-table px-4">
        <Card className="w-full">
          <CardContent>
            <SettingsHint>
              Recorder's proxy is set in the desktop app, or with <code>vod proxy</code> on the computer the
              recorder runs on.
            </SettingsHint>
          </CardContent>
        </Card>
      </div>
    )
  }

  const status: ProxyStatus | null = liveStatus ?? saved?.status ?? null
  const dirty = !!saved && !!form && formEdited(form, saved)

  const settings = (enabled: boolean): ProxySettings => ({
    enabled,
    host: form?.host.trim() ?? "",
    port: Number(form?.port) || 0,
    username: form?.username ?? "",
    password: form?.passwordTouched ? form.password : null,
  })

  const apply = async (call: () => Promise<ProxySaveResult>) => {
    setBusy(true)
    setError(null)
    try {
      const res = await call()
      if (res.ok) {
        setSaved(res.state)
        setForm(formFrom(res.state))
      } else {
        setError({ field: res.field, message: res.message })
      }
    } catch (err) {
      setError({ message: errorText(err) })
    } finally {
      setBusy(false)
    }
  }

  const runTest = async () => {
    setTest("running")
    try {
      setTest(await client.testProxy(settings(true)))
    } catch (err) {
      setTest({ ok: false, error: errorText(err), ms: 0 })
    }
  }

  const edit = (patch: Partial<ProxyForm>) => {
    setForm((f) => (f ? { ...f, ...patch } : f))
    setTest(null)
    const field = error?.field
    if (field && field in patch) setError(null)
  }

  // A whole link pasted or typed into Server is split into the fields.
  const splitLink = (text: string): boolean => {
    if (!looksLikeProxyLink(text)) return false
    try {
      const l = parseProxyLink(text)
      edit({
        host: l.host,
        port: l.port ? String(l.port) : form?.port ?? "",
        ...(l.username ? { username: l.username } : {}),
        ...(l.password ? { password: l.password, passwordTouched: true } : {}),
      })
      return true
    } catch (err) {
      setError({ field: "host", message: errorText(err) })
      return false
    }
  }
  const onPasteHost = (e: ClipboardEvent<HTMLInputElement>) => {
    if (splitLink(e.clipboardData.getData("text"))) e.preventDefault()
  }

  const fieldError = (f: ProxyField) =>
    error?.field === f ? <p className="text-sm text-destructive">{error.message}</p> : null
  const disabled = !connected || !saved || !form || busy || !saved.available
  const hasLogin = !!saved?.username || !!saved?.has_password

  return (
    <>
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <Card className="w-full">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-sm">
              <Network className="h-4 w-4" /> Proxy
            </CardTitle>
          </CardHeader>
          <CardContent className="space-y-6">
            <SettingsRow
              label="Use a SOCKS5 proxy"
              align="start"
              control={
                <div className="flex items-center gap-3">
                  <Switch
                    checked={saved?.enabled ?? false}
                    disabled={disabled}
                    onCheckedChange={(on) => void apply(() => client.setProxy(settings(on === true)))}
                  />
                  {status && <StatusLine status={status} />}
                </div>
              }
            >
              <SettingsHint>
                Sends every connection Recorder makes through your proxy, except those to this computer. The rest
                of your computer keeps its own connection. While it's on, Recorder never connects directly: if
                the proxy stops working, so do checks and recordings, until it works again.
              </SettingsHint>
              {saved && !saved.available && (
                <SettingsHint className="text-amber-600 dark:text-amber-500">
                  This recorder runs in a container, which takes the proxy from its environment instead: set
                  HTTPS_PROXY=socks5://user:password@host:port.
                </SettingsHint>
              )}
            </SettingsRow>

            <SettingsRow
              label="Server"
              align="start"
              control={
                <div className="flex gap-2">
                  <Input
                    aria-label="Server"
                    placeholder="proxy.example.com"
                    value={form?.host ?? ""}
                    disabled={disabled}
                    aria-invalid={error?.field === "host" || undefined}
                    onChange={(e) => edit({ host: e.target.value })}
                    onPaste={onPasteHost}
                    onBlur={(e) => void splitLink(e.target.value)}
                  />
                  <Input
                    aria-label="Port"
                    className="w-24"
                    inputMode="numeric"
                    placeholder="1080"
                    value={form?.port ?? ""}
                    disabled={disabled}
                    aria-invalid={error?.field === "port" || undefined}
                    onChange={(e) => edit({ port: e.target.value.replace(/\D/g, "").slice(0, 5) })}
                  />
                </div>
              }
            >
              {fieldError("host")}
              {fieldError("port")}
              <SettingsHint>You can paste a whole link, such as socks5://user:password@host:port.</SettingsHint>
            </SettingsRow>

            <SettingsRow
              label="Username"
              control={
                <Input
                  aria-label="Username"
                  autoComplete="off"
                  placeholder="None"
                  value={form?.username ?? ""}
                  disabled={disabled}
                  aria-invalid={error?.field === "username" || undefined}
                  onChange={(e) => edit({ username: e.target.value })}
                />
              }
            >
              {fieldError("username")}
            </SettingsRow>

            <SettingsRow
              label="Password"
              align="start"
              control={
                <Input
                  aria-label="Password"
                  type="password"
                  autoComplete="new-password"
                  placeholder={saved?.has_password && !form?.passwordTouched ? "Saved" : "None"}
                  value={form?.password ?? ""}
                  disabled={disabled}
                  aria-invalid={error?.field === "password" || undefined}
                  onChange={(e) => edit({ password: e.target.value, passwordTouched: true })}
                />
              }
            >
              {fieldError("password")}
              {saved?.login_error && (
                <p className="text-sm text-destructive">
                  The saved username and password can't be read: {saved.login_error}
                </p>
              )}
              <SettingsHint>
                Kept in this computer's credential store, never in config.toml, and sent only to your proxy.
                Typing a new one replaces the saved one.
              </SettingsHint>
            </SettingsRow>

            <SettingsRow
              label=""
              align="start"
              control={
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="sm"
                    disabled={disabled || !dirty}
                    onClick={() => void apply(() => client.setProxy(settings(saved?.enabled ?? false)))}
                  >
                    Save
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={disabled || !form?.host.trim() || test === "running"}
                    onClick={() => void runTest()}
                  >
                    {test === "running" ? "Testing…" : "Test connection"}
                  </Button>
                  {hasLogin && (
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={disabled}
                      onClick={() => void apply(() => client.forgetProxyLogin())}
                    >
                      Forget username and password
                    </Button>
                  )}
                </div>
              }
            >
              {test && test !== "running" && <TestLine result={test} />}
              {error && !error.field && <p className="text-sm text-destructive">{error.message}</p>}
            </SettingsRow>

            <SettingsRow label="While it's on" align="start" control={<Limits status={status} windows={proxyWindows} />}>
              <SettingsHint>
                <button
                  className="underline underline-offset-2"
                  onClick={() => void client.openExternal(DOCS_URL)}
                >
                  More about the proxy
                </button>
              </SettingsHint>
            </SettingsRow>
          </CardContent>
        </Card>
      </div>
    </>
  )
}

function StatusLine({ status }: { status: ProxyStatus }) {
  const where = status.server ?? "the proxy"
  switch (status.state) {
    case "ok":
      return (
        <span className="text-sm text-muted-foreground">
          On · working through {where}
          {status.checked_at ? ` (checked ${clock(status.checked_at)})` : ""}
        </span>
      )
    case "checking":
      return <span className="text-sm text-muted-foreground">On · testing {where}…</span>
    case "failing":
      return <span className="text-sm text-amber-600 dark:text-amber-500">On · not working: {status.error}</span>
    default:
      return <span className="text-sm text-muted-foreground">Off · Recorder connects directly</span>
  }
}

function TestLine({ result }: { result: ProxyTestResult }) {
  if (result.ok) {
    return <p className="text-sm text-muted-foreground">It works: connected through it in {result.ms} ms.</p>
  }
  return (
    <p className="text-sm text-destructive">
      {result.step ? `${STEP[result.step] ?? result.step} failed: ` : ""}
      {result.error}
    </p>
  )
}

function Limits({ status, windows }: { status: ProxyStatus | null; windows: ProxyWindows | null }) {
  return (
    <ul className="list-disc space-y-1 pl-4 text-sm text-muted-foreground">
      {windows?.supported ? (
        <li>
          Platform sign-in windows, page checks and streamer pictures go through the proxy once Recorder has
          been restarted with it on. Until Recorder is restarted after turning it on or off, they stay closed
          and pictures show initials.
        </li>
      ) : (
        <>
          <li>
            Platform sign-in windows and page checks stay closed, because they can't use the proxy yet. Turn it
            off to sign in to a platform.
          </li>
          <li>Streamer pictures show initials.</li>
        </>
      )}
      <li>
        Updates to the app pause; download new versions from vodlabs.io. The Recorder service still updates,
        through the proxy.
      </li>
      <li>
        Platforms that stream over WebRTC can't be recorded through a SOCKS5 proxy.
        {status?.webrtc_refused_at ? ` One was refused at ${clock(status.webrtc_refused_at)}.` : ""}
      </li>
      <li>
        A proxy that changes its address between connections can break platforms that tie a stream to the
        address that asked for it.
      </li>
      {status?.enabled && status.relay_error && (
        <li className="text-amber-600 dark:text-amber-500">
          This app's own downloads can't reach the proxy: {status.relay_error}
        </li>
      )}
      {windows?.supported && windows.refused && !(status?.enabled && status.relay_error) && (
        <li className="text-amber-600 dark:text-amber-500">{windows.refused}</li>
      )}
    </ul>
  )
}
