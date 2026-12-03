// Client-local UI preferences (theme, language, table column visibility and page size).

export interface Preferences {
  theme: string
  dashboard_column_visibility: { [key: string]: boolean }
  dashboard_page_size: number
  // Whether the first-run welcome has been through. Stored per client rather
  // than in the daemon's config: it is about this front end having explained
  // itself, and a second machine's app should explain itself too.
  welcome_seen: boolean
  // Where recordings play by default on a host that has both: the app's own
  // player, or the OS default video player.
  player: "app" | "os"
  // The language picked in Settings, or "system" to follow the OS. Read
  // directly by i18n/index.ts, so the first render uses it.
  language: string
}

const PREFS_KEY = "vodlabs-recorder-preferences"

export async function loadPreferences(): Promise<Partial<Preferences>> {
  const raw = localStorage.getItem(PREFS_KEY)
  if (raw) {
    try {
      return JSON.parse(raw) as Partial<Preferences>
    } catch {
      return {}
    }
  }
  return {}
}

export async function savePreferences(prefs: Preferences): Promise<void> {
  localStorage.setItem(PREFS_KEY, JSON.stringify(prefs))
}
