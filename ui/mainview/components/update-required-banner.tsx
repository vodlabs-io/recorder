import { useTranslation } from "react-i18next"
import { CircleArrowUp } from "lucide-react"
import { Banner, PAGE_BANNER } from "@/components/banner"
import { Button } from "@/components/ui/button"
import { appStore } from "@/state/app-state"

// UpdateRequiredBanner explains a daemon the service has stopped serving.
//
// Below the minimum supported version the service refuses everything but the
// heartbeat, so nothing is checked and nothing records — while the app itself
// keeps working, which reads as a broken install rather than a version that is
// simply too old. The heartbeat is answered precisely so this can be said.
export function UpdateRequiredBanner() {
  const { t } = useTranslation("banners", { keyPrefix: "updateRequired" })
  const updateRequired = appStore((s) => s.daemon.updateRequired)
  const recommended = appStore((s) => s.daemon.recommendedVersion)

  if (!updateRequired) return null

  return (
    <Banner tone="danger" className={PAGE_BANNER} icon={CircleArrowUp} align="start"
      action={
        <Button size="sm" variant="outline" onClick={() => { window.location.hash = "#/update" }}>
          {t("update")}
        </Button>
      }
    >
      <span className="font-medium">{t("title")}</span>
      <span className="text-muted-foreground">
        {" "}
        {recommended ? t("textVersion", { version: recommended }) : t("text")}
      </span>
    </Banner>
  )
}

export default UpdateRequiredBanner
