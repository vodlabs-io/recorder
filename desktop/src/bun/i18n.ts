// The desktop host's i18next instance, for the text the Bun process writes
// itself: the tray, notifications, the app menu and the status lines it sends
// the window. It reads the same catalogs as the UI, in the OS's language.
import { createInstance } from "i18next";
import {
  defaultVariables,
  formattingLocale,
  resolveLanguage,
  sourceLanguage,
  supportedLanguages,
} from "../../../shared/i18n/languages";
import desktop from "../../../shared/i18n/locales/en/desktop.json";
import { hostLanguages } from "./host-languages";

const preferred = hostLanguages();

export const i18n = createInstance();

void i18n.init({
  lng: resolveLanguage(preferred),
  fallbackLng: sourceLanguage,
  supportedLngs: supportedLanguages,
  defaultNS: "desktop",
  ns: ["desktop"],
  resources: { en: { desktop } },
  initAsync: false,
  interpolation: { escapeValue: false, defaultVariables },
});

// locale is what the host writes numbers, sizes and dates in.
export function locale(): string {
  return formattingLocale(preferred, i18n.resolvedLanguage ?? sourceLanguage);
}
