import { Subjects } from "@shared/daemon/subjects"
import type {
  CloudLinkStart,
  CloudLinkStatus,
  ShareExclusion,
  ShareStatus,
} from "@shared/types"

// One daemon request on a sign-in or Sharing subject; each client supplies its
// own transport (the desktop's Bun proxy, or the Web UI's NATS session).
export type SharingRequest = (subject: string, payload: unknown) => Promise<unknown>

// SharingMethods are the DaemonClient's VodLabs account and Sharing calls,
// built once over a client's transport. They reach only this machine's daemon:
// nothing outside it can switch Sharing on or change what it shares.
export type SharingMethods = {
  // startCloudSignIn asks for a sign-in code and returns the page where the
  // user confirms it; the daemon watches for the confirmation, and the result
  // arrives as daemon.cloudLinkStatus. Fails with a conflict when already
  // signed in.
  startCloudSignIn(): Promise<CloudLinkStart>
  // getCloudLinkStatus answers from what the daemon last saw, or with refresh,
  // asks the account.
  getCloudLinkStatus(refresh?: boolean): Promise<CloudLinkStatus>
  // cloudSignOut unlinks this Recorder; the account withdraws what it shared.
  cloudSignOut(): Promise<void>
  // getShareStatus is Sharing at a glance, and with vods, every VOD the last
  // pass looked at, over as many pages as they take.
  getShareStatus(vods?: boolean): Promise<ShareStatus>
  // setSharing turns Sharing on or off, or changes how fast files are hashed
  // or pieces go up to the share cache (bytes a second; 0 is the default).
  // Fields left out stay as they are.
  setSharing(change: { enabled?: boolean; hash_rate?: number; upload_rate?: number }): Promise<ShareStatus>
  // excludeFromSharing keeps what the exclusions match out of Sharing, and
  // includeInSharing removes them, each in one change.
  excludeFromSharing(...es: ShareExclusion[]): Promise<ShareStatus>
  includeInSharing(...es: ShareExclusion[]): Promise<ShareStatus>
}

// How many exclusions one request carries, to stay well under the daemon's
// message limit (1 MiB).
const MAX_EXCLUSIONS = 2000

export function sharingMethods(request: SharingRequest): SharingMethods {
  const getShareStatus = async (vods = false): Promise<ShareStatus> => {
    const ask = (offset: number) =>
      request(Subjects.shareStatus, { vods, offset }) as Promise<ShareStatus>
    const status = await ask(0)
    if (!vods) return status
    const all = [...(status.vods ?? [])]
    while (all.length < (status.vods_total ?? 0)) {
      const page = (await ask(all.length)).vods ?? []
      if (page.length === 0) break
      all.push(...page)
    }
    return { ...status, vods: all }
  }
  const changeExclusions = async (subject: string, es: ShareExclusion[]): Promise<ShareStatus> => {
    let status: ShareStatus | undefined
    for (let i = 0; i < es.length; i += MAX_EXCLUSIONS) {
      const exclusions = es.slice(i, i + MAX_EXCLUSIONS)
      status = (await request(subject, { exclusions })) as ShareStatus
    }
    return status ?? getShareStatus()
  }
  return {
    startCloudSignIn: () => request(Subjects.cloudLinkStart, {}) as Promise<CloudLinkStart>,
    getCloudLinkStatus: (refresh = false) =>
      request(Subjects.cloudLinkStatus, { refresh }) as Promise<CloudLinkStatus>,
    cloudSignOut: async () => {
      await request(Subjects.cloudLinkSignout, {})
    },
    getShareStatus,
    setSharing: (change) => request(Subjects.shareSet, change) as Promise<ShareStatus>,
    excludeFromSharing: (...es) => changeExclusions(Subjects.shareExclude, es),
    includeInSharing: (...es) => changeExclusions(Subjects.shareInclude, es),
  }
}
