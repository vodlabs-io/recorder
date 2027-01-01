import { AlertTriangle } from "lucide-react"
import { useLocation } from "react-router-dom"
import { Banner, PAGE_BANNER } from "@/components/banner"
import { Button } from "@/components/ui/button"
import { appStore } from "@/state/app-state"

// ProxyBanner heads every screen while Recorder's proxy is on and not working:
// nothing is checked or recorded until it works again, since Recorder never
// connects without it.
export function ProxyBanner() {
  const proxy = appStore((s) => s.daemon.proxy)
  const connected = appStore((s) => s.connection.state === "connected")
  const onNetwork = useLocation().pathname === "/settings/network"
  if (!connected || !proxy?.enabled || proxy.state !== "failing") return null
  return (
    <Banner
      className={PAGE_BANNER}
      icon={AlertTriangle}
      align="start"
      action={
        onNetwork ? undefined : (
          <Button size="sm" variant="outline" onClick={() => (window.location.hash = "#/settings/network")}>
            Network settings
          </Button>
        )
      }
    >
      <span className="font-medium">Recorder's proxy isn't working.</span>{" "}
      <span className="text-muted-foreground">
        {proxy.error ? `${proxy.error}. ` : ""}Nothing is checked or recorded until it works again, because Recorder
        doesn't connect without it.
      </span>
    </Banner>
  )
}
