import { useEffect, useState } from "react"
import { RefreshCw } from "lucide-react"
import { Button } from "@/components/ui/button"
import { appStore } from "@/state/app-state"
import { recheckStorage, storageRecheckStore } from "@/state/storage-recheck"
import type { StorageRoot } from "@/lib/daemon"
import { cn } from "@/lib/utils"

// How long the outcome of a check stays beside the button.
const OUTCOME_MS = 6000

// RecheckStorageButton has the daemon look at the Storage roots again now, for
// a user who has just reconnected a drive or fixed a folder. A folder that is
// back drops out of every screen on its own, so the button only speaks up when
// the check found one of paths still unavailable, or could not finish.
export function RecheckStorageButton({
  paths,
  onChecked,
  className,
}: {
  // The folders this button is offered for. Omitted, any unavailable root counts.
  paths?: string[]
  // Called after a check with the roots among paths that are still unavailable.
  onChecked?: (still: StorageRoot[]) => void
  className?: string
}) {
  const connected = appStore((s) => s.connection.state === "connected")
  const checking = storageRecheckStore((s) => s.checking)
  const [outcome, setOutcome] = useState<{ text: string; detail?: string } | null>(null)

  useEffect(() => {
    if (!outcome) return
    const t = setTimeout(() => setOutcome(null), OUTCOME_MS)
    return () => clearTimeout(t)
  }, [outcome])

  async function check() {
    setOutcome(null)
    try {
      const roots = await recheckStorage()
      const still = roots.filter(
        (r) => r.state === "unknown" && (!paths || r.paths.some((p) => paths.includes(p))),
      )
      onChecked?.(still)
      if (still.length > 0) {
        setOutcome({
          text: "Still unavailable",
          detail: still.map((r) => r.error ?? r.paths[0]).join("\n"),
        })
      }
    } catch (e) {
      setOutcome({
        text: "Couldn't check",
        detail: e instanceof Error ? e.message : String(e),
      })
    }
  }

  return (
    <span className={cn("flex shrink-0 items-center gap-2", className)}>
      {outcome && (
        <span
          className="text-xs text-amber-600 dark:text-amber-500"
          title={outcome.detail}
          role="status"
        >
          {outcome.text}
        </span>
      )}
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={!connected || checking}
        onClick={() => void check()}
      >
        <RefreshCw className={cn(checking && "animate-spin")} />
        {checking ? "Checking…" : "Check again"}
      </Button>
    </span>
  )
}
