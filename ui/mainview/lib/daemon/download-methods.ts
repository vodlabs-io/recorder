import { Subjects } from "@shared/daemon/subjects"
import type { DownloadJob, DownloadQueue } from "@shared/types"

// One daemon request on a Download queue subject; each client supplies its own
// transport (the desktop's Bun proxy, or the Web UI's NATS session).
export type DownloadRequest = (subject: string, payload: unknown) => Promise<unknown>

// DownloadMethods are the DaemonClient's Download queue calls. Queue changes
// announce themselves via snapshot.downloads.queueRev (re-pull the list) and
// running Downloads' progress via snapshot.downloads.progress. LOCAL-ONLY:
// these subjects are never bridged to the Dashboard.
export type DownloadMethods = {
  // enqueueDownload adds a Shared VOD by its vod.garden link or id. The
  // daemon asks VodLabs about it first, so a link that can't be downloaded
  // fails here, with a message to show.
  enqueueDownload(link: string): Promise<DownloadJob>
  listDownloads(): Promise<DownloadQueue>
  pauseDownload(id: number): Promise<void>
  resumeDownload(id: number): Promise<void>
  setDownloadsPaused(paused: boolean): Promise<void>
  // setDownloadRate limits download speed, in bytes a second; 0 is none.
  setDownloadRate(bytesPerSecond: number): Promise<void>
  // cancelDownload stops a Download and deletes what it fetched.
  cancelDownload(id: number): Promise<void>
  retryDownload(id: number): Promise<void>
  removeDownload(id: number): Promise<void>
  reorderDownload(id: number, direction: "up" | "down" | "top"): Promise<void>
}

export function downloadMethods(request: DownloadRequest): DownloadMethods {
  const op = (subject: string) => async (id: number) => {
    await request(subject, { id })
  }
  return {
    enqueueDownload: (link) => request(Subjects.downloadEnqueue, { link }) as Promise<DownloadJob>,
    listDownloads: () => request(Subjects.downloadList, {}) as Promise<DownloadQueue>,
    pauseDownload: op(Subjects.downloadPause),
    resumeDownload: op(Subjects.downloadResume),
    setDownloadsPaused: async (paused) => {
      await request(paused ? Subjects.downloadPause : Subjects.downloadResume, { all: true })
    },
    setDownloadRate: async (bytesPerSecond) => {
      await request(Subjects.downloadSetRate, { bytes_per_second: bytesPerSecond })
    },
    cancelDownload: op(Subjects.downloadCancel),
    retryDownload: op(Subjects.downloadRetry),
    removeDownload: op(Subjects.downloadRemove),
    reorderDownload: async (id, direction) => {
      await request(Subjects.downloadReorder, { id, direction })
    },
  }
}
