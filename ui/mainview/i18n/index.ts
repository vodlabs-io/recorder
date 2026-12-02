// The UI's i18next instance, shared by the desktop webview and the Web UI.
// Importing this module initializes it; both entry points do so before the
// first render.
import { createInstance } from "i18next";
import { initReactI18next } from "react-i18next";
import { resolveLanguage, sourceLanguage, supportedLanguages } from "@shared/i18n/languages";
import about from "@shared/i18n/locales/en/about.json";
import common from "@shared/i18n/locales/en/common.json";

// English is bundled, so the first render never waits on a catalog.
const resources = { en: { common, about } };

export const i18n = createInstance();

void i18n.use(initReactI18next).init({
	lng: resolveLanguage(navigator.languages ?? [navigator.language]),
	fallbackLng: sourceLanguage,
	supportedLngs: supportedLanguages,
	defaultNS: "common",
	ns: Object.keys(resources.en),
	resources,
	initAsync: false,
	// React escapes what it renders.
	interpolation: { escapeValue: false },
	react: { useSuspense: false },
});

document.documentElement.lang = i18n.resolvedLanguage ?? sourceLanguage;
