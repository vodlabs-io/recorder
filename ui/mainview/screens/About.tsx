import { useEffect, useState, type ReactNode } from "react"
import { Trans, useTranslation } from "react-i18next"
import { Card, CardContent } from "@/components/ui/card"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import {
  Bug,
  Check,
  ClipboardCopy,
  ExternalLink,
  FolderOpen,
  Share2,
} from "lucide-react"
import { ConnectionBanner } from "@/components/connection-banner"
import { BugReportDialog } from "@/components/bug-report-dialog"
import { refreshErrorReports } from "@/lib/error-reports"
import { PollingIntervals } from "@/components/polling-intervals"
import { appStore } from "@/state/app-state"
import { getDaemonClient, type DaemonInfo } from "@/lib/daemon"
import { formatDuration } from "@shared/i18n/format"
import { locale } from "@/i18n"

// uptimeTickMs is how often the uptime figure is recomputed. It is rendered no
// finer than minutes, so a slow tick keeps it honest without re-rendering the
// screen every second.
const uptimeTickMs = 30_000

// Stat is one cell of the summary card. Nothing wraps: the card is a single
// fixed-height row that grows sideways as cells are added.
function Stat({ label, value }: { label: string; value: string | number }) {
  return (
    <div className="whitespace-nowrap">
      <div className="text-muted-foreground">{label}</div>
      <div className="text-2xl">{value}</div>
    </div>
  )
}

function PathRow({
  label,
  path,
  openable = true,
}: {
  label: string
  path: string
  // openable is false for a containerized daemon: the path lives inside the
  // container's filesystem, so there's nothing the host can open.
  openable?: boolean
}) {
  const { t } = useTranslation(["about", "common"])
  if (!path) return null
  // Hosts without a file manager to reveal paths in (the Web UI)
  // show the bare path; "in container" keeps its badge either way.
  const canOpen = getDaemonClient().capabilities.openPath
  return (
    <div className="grid grid-cols-[110px_1fr_auto] items-center gap-x-4 gap-y-1">
      <span className="text-right text-sm text-muted-foreground">{label}</span>
      <span className="wrap-break-word font-mono text-xs">{path}</span>
      {!openable ? (
        <Badge variant="outline" className="font-normal text-muted-foreground">
          {t("paths.inContainer")}
        </Badge>
      ) : canOpen ? (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-7"
          onClick={() => getDaemonClient().openPath(path)}
        >
          <FolderOpen className="h-4 w-4" />
          <span>{t("common:open")}</span>
        </Button>
      ) : (
        <span />
      )}
    </div>
  )
}
// LinkOut opens a URL in the user's own browser. The app has no business
// rendering vodlabs.io inside itself, and a link that silently does nothing is
// worse than none.
function LinkOut({ href, children }: { href: string; children: ReactNode }) {
  return (
    <Button
      variant="link"
      className="h-auto p-0 text-sm"
      onClick={() => getDaemonClient().openExternal(href)}
    >
      {children}
      <ExternalLink className="ml-1 h-3 w-3" />
    </Button>
  )
}

// logFolderOf returns the directory a log file sits in, so "Open logs folder"
// can reveal all of them at once rather than one file.
function logFolderOf(logPath: string): string {
  const cut = Math.max(logPath.lastIndexOf("/"), logPath.lastIndexOf("\\"))
  return cut > 0 ? logPath.slice(0, cut) : ""
}


export function About() {
  const { t } = useTranslation(["about", "common"])
  const connection = appStore((s) => s.connection)
  const connected = connection.state === "connected"
  const daemon = appStore((s) => s.daemon)
  const appVersion = appStore((s) => s.updateState.app.currentVersion)
  // A development build also names the checkout it runs from. Like the rest of
  // the diagnostics and the bug form, it stays in English for maintainers.
  const appBuild = appStore((s) => s.updateState.app.build)
  const appDetails = appBuild ? `${appVersion} (dev build from ${appBuild})` : appVersion

  const [info, setInfo] = useState<DaemonInfo | null>(null)
  const [error, setError] = useState<string | null>(null)
  // Total archived sessions. Read as a one-session page rather than through the
  // shared listing: only the count is shown here, and the whole archive can be
  // thousands of sessions to download.
  const [vodTotal, setVodTotal] = useState<number | null>(null)
  const [copied, setCopied] = useState(false)
  const [desktopLog, setDesktopLog] = useState("")
  const [bugOpen, setBugOpen] = useState(false)
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    if (!connected) return
    getDaemonClient()
      .getInfo()
      .then((i) => {
        setInfo(i)
        setError(null)
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e)))
    getDaemonClient()
      .listVodsPage(0, 1)
      .then((p) => setVodTotal(p.total))
      .catch(() => setVodTotal(null))
  }, [connected])

  // The host's own log file, unlike the daemon's paths, doesn't depend on the
  // daemon connection.
  useEffect(() => {
    getDaemonClient()
      .getDesktopLogPath()
      .then(setDesktopLog)
      .catch(() => setDesktopLog(""))
  }, [])

  useEffect(() => {
    if (connected) void refreshErrorReports()
  }, [connected])

  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), uptimeTickMs)
    return () => clearInterval(id)
  }, [])

  // A bug report needs the build and the machine, and asking a user to find
  // them is how reports arrive without them. Nothing is uploaded: this opens
  // the GitHub bug form with its versions field filled in, which the user
  // reads before posting. reportId names a report already sent from the bug
  // report dialog, so the two can be matched.
  const openIssue = (reportId?: string) => {
    const details = [
      ...(reportId ? [`Report ID: ${reportId}`] : []),
      `App: ${appDetails || "—"}`,
      `Daemon: ${info?.version ?? daemon.version ?? "—"}${info?.commit ? ` (${info.commit.slice(0, 12)})` : ""}`,
      `System: ${info ? `${info.os}/${info.arch}` : "—"}`,
    ].join("\n")
    getDaemonClient().openExternal(
      "https://github.com/vodlabs-io/recorder/issues/new?template=bug.yml&details=" +
        encodeURIComponent(details),
    )
  }

  const logFolder = logFolderOf(info?.daemon_log_file_path ?? "")

  const uptimeSec =
    connected && daemon.startTime !== null ? Math.floor(now / 1000) - daemon.startTime : null
  const language = locale()
  const uptime = uptimeSec === null ? "—" : formatDuration(uptimeSec, language)

  // Everything a maintainer asks for after "what happened", in one paste. It
  // is built from what is already on this screen, so a user can read it before
  // sending it — and nothing leaves the machine on its own.
  const copyDiagnostics = async () => {
    const lines = [
      `App:      ${appDetails || "—"}`,
      `Daemon:   ${info?.version ?? daemon.version ?? "—"}${info?.commit ? ` (${info.commit})` : ""}`,
      `System:   ${info ? `${info.os}/${info.arch}` : "—"}`,
      `Service:  ${info?.cloud_api_url ?? "—"}`,
      `Reachable: ${daemon.service ? (daemon.service.reachable ? "yes" : `no, since ${daemon.service.since}`) : "—"}`,
      `Streamers: ${daemon.subscriptionCount}, recording ${daemon.workerCount}`,
      `Uptime:   ${uptimeSec === null ? "—" : formatDuration(uptimeSec, "en")}`,
      `Logs:     ${info?.daemon_log_file_path ?? "—"}`,
    ]
    try {
      await navigator.clipboard.writeText(lines.join("\n"))
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    } catch {
      setCopied(false)
    }
  }

  return (
    <>
      <BugReportDialog
        open={bugOpen}
        onOpenChange={setBugOpen}
        appVersion={appVersion ?? undefined}
        openIssue={openIssue}
      />
      <ConnectionBanner />
      <div className="mx-auto my-4 flex w-full max-w-table flex-col gap-4 px-4">
        <Card>
          <CardContent>
            {/* One row, however many cells: the card keeps its height and
                scrolls sideways rather than clipping on a narrow window. */}
            <div className="flex gap-6 overflow-x-auto">
              <Stat label={t("stats.subscribed")} value={daemon.subscriptionCount} />
              <Stat label={t("stats.recording")} value={daemon.workerCount} />
              <Stat label={t("stats.vods")} value={vodTotal ?? "—"} />
              {/* The Web UI has no build of its own to report. */}
              {appVersion && (
                <Stat
                  label={t("stats.appVersion")}
                  value={appBuild ? t("stats.devVersion", { version: appVersion }) : appVersion}
                />
              )}
              <Stat
                label={t("stats.daemonVersion")}
                value={info?.version || daemon.version || "—"}
              />
              <Stat label={t("stats.daemonUptime")} value={uptime} />
            </div>
          </CardContent>
        </Card>
        <Card>
          <CardContent className="space-y-3">
            <div className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
              <LinkOut href="https://vodlabs.io">{t("links.website")}</LinkOut>
              <LinkOut href="https://vodlabs.io/docs">{t("links.docs")}</LinkOut>
              <LinkOut href="https://github.com/vodlabs-io/recorder">{t("links.source")}</LinkOut>
              <LinkOut href="https://vodlabs.io/privacy">{t("links.privacy")}</LinkOut>
              <LinkOut href="https://github.com/vodlabs-io/recorder/blob/main/LICENSE">
                {t("links.license")}
              </LinkOut>
              <LinkOut href="https://github.com/vodlabs-io/recorder/blob/main/THIRD_PARTY_NOTICES.md">
                {t("links.notices")}
              </LinkOut>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="outline" onClick={() => setBugOpen(true)}>
                <Bug className="mr-1 h-3 w-3" />
                {t("actions.reportBug")}
              </Button>
              <Button size="sm" variant="outline" onClick={copyDiagnostics}>
                {copied ? (
                  <>
                    <Check className="mr-1 h-3 w-3" />
                    {t("actions.copied")}
                  </>
                ) : (
                  <>
                    <ClipboardCopy className="mr-1 h-3 w-3" />
                    {t("actions.copyDiagnostics")}
                  </>
                )}
              </Button>
              {logFolder && getDaemonClient().capabilities.openPath && (
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => getDaemonClient().openPath(logFolder)}
                >
                  <FolderOpen className="mr-1 h-3 w-3" />
                  {t("actions.openLogs")}
                </Button>
              )}
            </div>
            <p className="text-xs text-muted-foreground">{t("disclaimer")}</p>
          </CardContent>
        </Card>
        <Card>
          <CardContent>
            <PollingIntervals />
          </CardContent>
        </Card>
        <Card>
          <CardContent>
            {!info ? (
              <p className="text-sm text-muted-foreground">
                {connected ? t("daemon.loading") : t("common:daemonNotConnected")}
                {error ? ` ${error}` : ""}
              </p>
            ) : (
              <div>
                <div className="space-y-2">
                  <div className="grid grid-cols-[110px_1fr_auto] items-center gap-x-4">
                    <span className="text-right text-sm text-muted-foreground">
                      {t("daemon.url")}
                    </span>
                    <span className="font-mono text-xs">{info.nats_url}</span>
                    <span />
                  </div>

                  <PathRow
                    label={t("paths.download")}
                    path={info.download_dir}
                    openable={!info.container}
                  />
                  {/* Empty when archiving is off, which PathRow renders as nothing. */}
                  <PathRow
                    label={t("paths.archive")}
                    path={info.archive_dir}
                    openable={!info.container}
                  />
                  <PathRow
                    label={t("paths.config")}
                    path={info.config_file_path}
                    openable={!info.container}
                  />
                  <PathRow
                    label={t("paths.streamers")}
                    path={info.streamers_file_path}
                    openable={!info.container}
                  />
                  {/* In a container the daemon logs to stdout (logger.mode=console),
                      not to files, so there's nothing on the host to open. */}
                  {!info.container && (
                    <>
                      <PathRow
                        label={t("paths.daemonLog")}
                        path={info.daemon_log_file_path}
                      />
                      <PathRow
                        label={t("paths.sessionLog")}
                        path={info.session_log_file_path}
                      />
                      <PathRow
                        label={t("paths.processingLog")}
                        path={info.processing_log_file_path}
                      />
                      <PathRow
                        label={t("paths.cloudLog")}
                        path={info.cloud_log_file_path}
                      />
                      <PathRow
                        label={t("paths.scraperLog")}
                        path={info.scraper_log_file_path}
                      />
                    </>
                  )}
                  {/* The app's own log, written wherever the app runs — including
                      alongside a containerized daemon. */}
                  <PathRow label={t("paths.desktopLog")} path={desktopLog} />
                  {info.container && (
                    <p className="pt-1 text-xs text-muted-foreground">
                      <Trans
                        t={t}
                        i18nKey="daemon.containerPaths"
                        values={{ file: "compose.yaml", command: "docker compose logs -f" }}
                        components={{ cmd: <span className="font-mono" /> }}
                      />
                    </p>
                  )}
                </div>
              </div>
            )}
          </CardContent>
        </Card>
        {connected &&
          (daemon.serverVersion || daemon.serverStartedAt !== null) && (
            <p className="self-end text-xs text-muted-foreground">
              {daemon.serverVersion && t("backend.version", { version: daemon.serverVersion })}
              {daemon.serverStartedAt !== null && (
                <>
                  {daemon.serverVersion && " · "}
                  {t("backend.uptime", {
                    uptime: formatDuration(Math.floor(now / 1000) - daemon.serverStartedAt, language),
                  })}
                </>
              )}
            </p>
          )}
      </div>
    </>
  )
}

export default About
