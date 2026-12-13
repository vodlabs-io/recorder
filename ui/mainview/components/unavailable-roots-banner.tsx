import { useEffect, useState } from "react"
import { AlertTriangle, RefreshCw } from "lucide-react"
import { Banner, PAGE_BANNER } from "@/components/banner"
import { RecheckStorageButton } from "@/components/recheck-storage-button"
import type { StorageRoot } from "@/lib/daemon"

// UnavailableRootsBanner reports Storage roots the archive scan could not walk.
// Unlike LowSpaceBanner this is driven by the scan result rather than the
// daemon's disk samples, so it takes the roots and whether a scan is running as
// props. When Check again finds the roots reachable, the banner says their VODs
// are being listed until that scan ends; onRechecked re-reads the listing so the
// screen sees the scan start.
export function UnavailableRootsBanner({
  roots,
  scanning = false,
  onRechecked,
}: {
  roots: string[]
  scanning?: boolean
  onRechecked?: () => Promise<void> | void
}) {
  // "checked": the roots answered; "listed": the listing read after that has
  // arrived, so the next time scanning is false the scan is over.
  const [listing, setListing] = useState<"checked" | "listed" | null>(null)

  useEffect(() => {
    if (listing === "listed" && !scanning) setListing(null)
  }, [listing, scanning])

  async function rechecked(still: StorageRoot[]) {
    if (still.length > 0) return
    setListing("checked")
    try {
      await onRechecked?.()
    } finally {
      setListing((l) => (l ? "listed" : l))
    }
  }

  if (roots.length === 0) return null

  if (listing) {
    return (
      <Banner className={PAGE_BANNER} tone="info" icon={RefreshCw} iconClassName="animate-spin">
        {roots.length === 1
          ? `Listing the VODs in ${roots[0]}…`
          : `Listing the VODs in ${roots.length} storage roots…`}
      </Banner>
    )
  }

  return (
    <Banner
      className={PAGE_BANNER}
      icon={AlertTriangle}
      action={<RecheckStorageButton paths={roots} onChecked={(still) => void rechecked(still)} />}
    >
      {roots.length === 1
        ? `1 storage root is unavailable: ${roots[0]}`
        : `${roots.length} storage roots are unavailable (offline drive?).`}
    </Banner>
  )
}

export default UnavailableRootsBanner
