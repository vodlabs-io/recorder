// ImportFollowsSlice opens the import of followed accounts, which the Accounts
// page and Add Streamer both offer, and the one place it sends the user to: the
// Dashboard, to find a Streamer they can do without.
export interface ImportFollowsSlice {
  // The platform to import from and the Tags to start with, or null.
  importFollows: { platform: string; tags: string[] } | null
  openImportFollows: (platform: string, tags?: string[]) => void
  closeImportFollows: () => void
  // Asks the Dashboard to list the Streamers that were live longest ago first.
  longestOfflineRequested: boolean
  showLongestOffline: () => void
  clearLongestOfflineRequest: () => void
}

export const createImportFollowsSlice = (set: any): ImportFollowsSlice => ({
  importFollows: null,
  openImportFollows: (platform, tags = []) => set({ importFollows: { platform, tags } }),
  closeImportFollows: () => set({ importFollows: null }),

  longestOfflineRequested: false,
  showLongestOffline: () => {
    set({ importFollows: null, longestOfflineRequested: true })
    window.location.hash = "#/dashboard"
  },
  clearLongestOfflineRequest: () => set({ longestOfflineRequested: false }),
})
