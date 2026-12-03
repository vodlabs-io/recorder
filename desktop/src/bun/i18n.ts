// The desktop host's i18next instance, for the text the Bun process writes
// itself: the tray, notifications, the app menu and the status lines it sends
// the window. It reads the same catalogs as the UI, in the language picked in
// the app's Settings, or else the OS's.
import { createInstance } from "i18next";
import {
  defaultVariables,
  formattingLocale,
  languageFor,
  sourceLanguage,
  supportedLanguages,
  systemLanguage,
  type LanguageChoice,
} from "../../../shared/i18n/languages";
import en from "../../../shared/i18n/locales/en/desktop.json";
import es from "../../../shared/i18n/locales/es/desktop.json";
import ptBR from "../../../shared/i18n/locales/pt-BR/desktop.json";
import { hostLanguages } from "./host-languages";

// Every language's host catalog. The host is bundled by Bun, which has no
// glob import, so each language is listed; i18n.test.ts checks the list.
export const desktopCatalogs: Record<string, typeof en> = { en, es, "pt-BR": ptBR };

const preferred = hostLanguages();
let choice: LanguageChoice = systemLanguage;

export const i18n = createInstance();

void i18n.init({
  lng: languageFor(choice, preferred),
  fallbackLng: sourceLanguage,
  supportedLngs: supportedLanguages,
  defaultNS: "desktop",
  ns: ["desktop"],
  resources: Object.fromEntries(Object.entries(desktopCatalogs).map(([lng, desktop]) => [lng, { desktop }])),
  initAsync: false,
  interpolation: { escapeValue: false, defaultVariables },
});

// systemLanguages is the OS's language list, most preferred first.
export function systemLanguages(): string[] {
  return [...preferred];
}

// setLanguageChoice applies the language picked in Settings ("system" to follow
// the OS), reporting whether the host's language changed.
export async function setLanguageChoice(next: LanguageChoice): Promise<boolean> {
  choice = next;
  const language = languageFor(choice, preferred);
  if (language === i18n.language) return false;
  await i18n.changeLanguage(language);
  return true;
}

// locale is what the host writes numbers, sizes and dates in.
export function locale(): string {
  return formattingLocale(preferred, i18n.resolvedLanguage ?? sourceLanguage);
}
