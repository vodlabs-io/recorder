import type { LanguageChoice } from "@shared/i18n/languages"
import { languageChoice, setLanguageChoice, setSystemLanguages } from "@/i18n"
import { getDaemonClient } from "@/lib/daemon"
import { appStore } from "@/state/app-state"

// syncHostLanguage runs once on start: it takes the host's full list of the OS's
// languages (the desktop webview reports only the first) and tells the host the
// language picked in Settings, in case it was changed while the host was away.
// Gives up after `timeoutMs`, so a slow host never holds back the first render.
export async function syncHostLanguage(timeoutMs: number): Promise<void> {
  const client = getDaemonClient()
  const sync = Promise.all([
    client.getSystemLanguages().catch(() => [] as string[]),
    client.setAppLanguage(languageChoice()).catch(() => {}),
  ]).then(([system]) => setSystemLanguages(system))
  await Promise.race([sync, new Promise((resolve) => setTimeout(resolve, timeoutMs))])
}

// chooseLanguage applies a language picked in Settings ("system" to follow the
// OS) and keeps it with the client's preferences and on the host.
export async function chooseLanguage(choice: LanguageChoice): Promise<void> {
  await appStore.getState().persistPrefs({ language: choice })
  await setLanguageChoice(choice)
  await getDaemonClient().setAppLanguage(choice).catch(() => {})
}
