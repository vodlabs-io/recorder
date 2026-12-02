import { useTranslation } from "react-i18next"
import { formatMediaLength } from "@/i18n/format"
import { useCallback, useEffect, useState } from "react"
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
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from "@/components/ui/sheet"
import { cn } from "@/lib/utils"
import { appStore } from "@/state/app-state"
import { getDaemonClient, type CloudIntervals } from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"

// healthColor maps an estimate against the target to a dot color: green when at
// or under target, yellow above it, slate when unknown.
function healthColor(estSec: number | null, targetSec: number): string {
  if (estSec === null || targetSec <= 0) return "bg-slate-500"
  return estSec <= targetSec ? "bg-green-500" : "bg-yellow-500"
}

export function PollingIntervals() {
  const { t } = useTranslation("common", { keyPrefix: "polling" })
  const { t: tc } = useTranslation("common")
  const connection = appStore((s) => s.connection)
  const connected = connection.state === "connected"

  const [data, setData] = useState<CloudIntervals | null>(null)
  const [error, setError] = useState<string | null>(null)

  const fetchIntervals = useCallback(async () => {
    try {
      const res = await getDaemonClient().getCloudIntervals()
      setData(res)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    }
  }, [])

  // Fetch on mount (once connected) and whenever the window regains focus, so the
  // numbers refresh both when switching to this tab and when returning to the app.
  useEffect(() => {
    if (!connected) return
    fetchIntervals()
    const onFocus = () => fetchIntervals()
    window.addEventListener("focus", onFocus)
    return () => window.removeEventListener("focus", onFocus)
  }, [connected, fetchIntervals])

  const targetSec = data?.target_seconds ?? 0

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between gap-4 text-sm">
        <div className="flex flex-col gap-0.5">
          <span className="font-medium">{t("title")}</span>
          <span className="text-xs text-muted-foreground">{t("summary")}</span>
        </div>

        <Sheet onOpenChange={(open) => open && connected && fetchIntervals()}>
          <SheetTrigger render={<Button size="sm" variant="outline" />}>
            {t("view")}
          </SheetTrigger>
          <SheetContent className="sm:max-w-md">
            <SheetHeader>
              <SheetTitle>{t("title")}</SheetTitle>
              <SheetDescription>{t("description")}</SheetDescription>
            </SheetHeader>

            <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 pb-4">
              <div className="rounded-md border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t("platform")}</TableHead>
                      <TableHead className="text-right">{t("interval")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {!data || data.intervals.length === 0 ? (
                      <TableRow>
                        <TableCell
                          colSpan={2}
                          className="h-24 text-center text-muted-foreground"
                        >
                          {!data
                            ? [connected ? t("loading") : tc("daemonNotConnected"), error].filter(Boolean).join(" ")
                            : t("none")}
                        </TableCell>
                      </TableRow>
                    ) : (
                      data.intervals.map((pi) => (
                        <TableRow key={pi.platform}>
                          <TableCell>
                            <span className="flex items-center gap-2">
                              <span
                                className={cn(
                                  "inline-flex h-2.5 w-2.5 rounded-full",
                                  healthColor(pi.estimated_seconds, targetSec),
                                )}
                              />
                              <span className="font-medium">
                                {platformDisplayName(pi.platform)}
                              </span>
                            </span>
                          </TableCell>
                          <TableCell className="text-right font-mono tabular-nums">
                            {pi.estimated_seconds === null
                              ? t("unknown")
                              : formatMediaLength(pi.estimated_seconds, "seconds")}
                          </TableCell>
                        </TableRow>
                      ))
                    )}
                  </TableBody>
                </Table>
              </div>

              {data && error && (
                <p className="text-xs text-destructive">{t("refreshFailed", { error })}</p>
              )}
            </div>
          </SheetContent>
        </Sheet>
      </div>
    </div>
  )
}

