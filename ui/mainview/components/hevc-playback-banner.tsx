import { ExternalLink, Film } from "lucide-react"
import { Banner, PAGE_BANNER } from "@/components/banner"
import { Button } from "@/components/ui/button"
import { getDaemonClient } from "@/lib/daemon"
import { HEVC_EXTENSIONS_URL, hasHEVC, lacksHEVCPlayback } from "@/lib/hevc"
import { appStore } from "@/state/app-state"
import { useRecordings } from "@/state/vods"

// HEVCPlaybackBanner tells a Windows user, once, how to play recordings saved
// in HEVC when this PC cannot: either answer hides it for good.
export function HEVCPlaybackBanner() {
  const connected = appStore((s) => s.connection.state === "connected")
  const seen = appStore((s) => !s.prefsHydrated || s.prefs.hevc_hint_seen === true)
  const { sessions } = useRecordings(connected)

  if (seen || !lacksHEVCPlayback() || !hasHEVC(sessions)) return null

  const dismiss = () => void appStore.getState().persistPrefs({ hevc_hint_seen: true })
  return (
    <Banner
      className={PAGE_BANNER}
      tone="info"
      icon={Film}
      action={
        <div className="flex shrink-0 gap-2">
          <Button size="sm" variant="ghost" onClick={dismiss}>
            Got it
          </Button>
          <Button
            size="sm"
            onClick={() => {
              void getDaemonClient().openExternal(HEVC_EXTENSIONS_URL)
              dismiss()
            }}
          >
            Get the extension
            <ExternalLink className="ml-1 h-3 w-3" />
          </Button>
        </div>
      }
    >
      <span className="font-medium">Some recordings need an add-on to play on this PC.</span>
      <span className="text-muted-foreground">
        {" "}
        To keep their full quality, they are saved in HEVC, a newer video format. Windows' own
        player opens them once Microsoft's HEVC Video Extensions are installed from the Microsoft
        Store. VLC opens them as they are.
      </span>
    </Banner>
  )
}

export default HEVCPlaybackBanner
