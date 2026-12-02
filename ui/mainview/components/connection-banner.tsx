import { useTranslation } from "react-i18next"
import type { TFunction } from "i18next"
import { AlertTriangle, Loader2 } from "lucide-react"
import { Banner, PAGE_BANNER } from "@/components/banner"
import { Button } from "@/components/ui/button"
import { appStore } from "@/state/app-state"
import type { ConnectionState } from "@/lib/daemon"

function labelFor(state: ConnectionState, t: TFunction<"banners", "connection">): string {
  switch (state) {
    case "connecting":
      return t("connecting")
    case "downloading":
      return t("downloading")
    case "disconnected":
      return t("disconnected")
    case "no-binary":
      return t("unavailable")
    default:
      return t("connected")
  }
}

export function ConnectionBanner() {
  const { t } = useTranslation("banners", { keyPrefix: "connection" })
  const connection = appStore((s) => s.connection)
  const retryConnect = appStore((s) => s.retryConnect)

  if (connection.state === "connected") return null
  // "downloading" is a first-run setup step, not an error: show a spinner and no
  // Retry, same as "connecting".
  const connecting =
    connection.state === "connecting" || connection.state === "downloading"

  return (
    <Banner
      className={PAGE_BANNER}
      icon={connecting ? Loader2 : AlertTriangle}
      iconClassName={connecting ? "animate-spin" : undefined}
      action={
        connecting ? undefined : (
          <Button size="sm" variant="outline" onClick={() => retryConnect()}>
            {t("retry")}
          </Button>
        )
      }
    >
      <span className="font-medium">{labelFor(connection.state, t)}</span>
      {connection.message ? (
        <span className="text-muted-foreground"> {connection.message}</span>
      ) : null}
    </Banner>
  )
}

export default ConnectionBanner
