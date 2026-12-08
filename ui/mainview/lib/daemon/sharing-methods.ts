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
  // pass looked at.
  getShareStatus(vods?: boolean): Promise<ShareStatus>
  // setSharing turns Sharing on or off, or changes how fast files are hashed
  // or pieces go up to the share cache (bytes a second; 0 is the default).
  // Fields left out stay as they are.
  setSharing(change: { enabled?: boolean; hash_rate?: number; upload_rate?: number }): Promise<ShareStatus>
  excludeFromSharing(e: ShareExclusion): Promise<ShareStatus>
  includeInSharing(e: ShareExclusion): Promise<ShareStatus>
}

export function sharingMethods(request: SharingRequest): SharingMethods {
  return {
    startCloudSignIn: () => request(Subjects.cloudLinkStart, {}) as Promise<CloudLinkStart>,
    getCloudLinkStatus: (refresh = false) =>
      request(Subjects.cloudLinkStatus, { refresh }) as Promise<CloudLinkStatus>,
    cloudSignOut: async () => {
      await request(Subjects.cloudLinkSignout, {})
    },
    getShareStatus: (vods = false) =>
      request(Subjects.shareStatus, { vods }) as Promise<ShareStatus>,
    setSharing: (change) => request(Subjects.shareSet, change) as Promise<ShareStatus>,
    excludeFromSharing: (e) => request(Subjects.shareExclude, e) as Promise<ShareStatus>,
    includeInSharing: (e) => request(Subjects.shareInclude, e) as Promise<ShareStatus>,
  }
}
