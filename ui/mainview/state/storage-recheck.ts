import { create } from "zustand"
import { getDaemonClient } from "@/lib/daemon"
import type { StorageRoot } from "@/lib/daemon"

// One Storage root re-check at a time, shared by every button that offers it:
// a click on one shows as checking on all of them, and a second click joins the
// check under way rather than queueing another.

export const storageRecheckStore = create<{ checking: boolean }>(() => ({
  checking: false,
}))

let inFlight: Promise<StorageRoot[]> | null = null

// recheckStorage asks the daemon to sample the Storage roots now and resolves to
// what it found. The fresh disk status reaches every screen through the daemon's
// KV watch as well.
export function recheckStorage(): Promise<StorageRoot[]> {
  if (!inFlight) {
    storageRecheckStore.setState({ checking: true })
    inFlight = getDaemonClient()
      .recheckStorage()
      .then((r) => r.roots)
      .finally(() => {
        inFlight = null
        storageRecheckStore.setState({ checking: false })
      })
  }
  return inFlight
}
