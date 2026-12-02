// The UI's i18next instance, shared by the desktop webview and the Web UI.
// Importing this module initializes it; both entry points do so before the
// first render.
import { createInstance } from "i18next";
import { initReactI18next } from "react-i18next";
import {
	defaultVariables,
	formattingLocale,
	pseudoLanguage,
	resolveLanguage,
	sourceLanguage,
	supportedLanguages,
} from "@shared/i18n/languages";
import type { Catalog } from "@shared/i18n/catalog";
import { pseudoCatalog } from "@shared/i18n/pseudo";
import about from "@shared/i18n/locales/en/about.json";
import accounts from "@shared/i18n/locales/en/accounts.json";
import banners from "@shared/i18n/locales/en/banners.json";
import cleanup from "@shared/i18n/locales/en/cleanup.json";
import common from "@shared/i18n/locales/en/common.json";
import dashboard from "@shared/i18n/locales/en/dashboard.json";
import dialogs from "@shared/i18n/locales/en/dialogs.json";
import encoding from "@shared/i18n/locales/en/encoding.json";
import settings from "@shared/i18n/locales/en/settings.json";
import sharing from "@shared/i18n/locales/en/sharing.json";
import streamer from "@shared/i18n/locales/en/streamer.json";
import update from "@shared/i18n/locales/en/update.json";
import vods from "@shared/i18n/locales/en/vods.json";

// English is bundled, so the first render never waits on a catalog.
const resources = { en: { common, about, accounts, banners, cleanup, dashboard, dialogs, encoding, settings, sharing, streamer, update, vods } };

// The languages the user's browser or OS prefers, most preferred first.
function preferredLanguages(): readonly string[] {
	if (typeof navigator === "undefined") return [];
	return navigator.languages ?? (navigator.language ? [navigator.language] : []);
}

// Development builds take a language from `?lng=` (kept in localStorage until
// `?lng=` is given empty), so the pseudo-locale can be switched on: `?lng=en-XA`.
const devLanguageKey = "vodlabs-recorder-dev-language";
function devLanguage(): string | null {
	if (!import.meta.env?.DEV || typeof location === "undefined") return null;
	const param = new URLSearchParams(location.search).get("lng");
	if (param !== null) {
		if (param) localStorage.setItem(devLanguageKey, param);
		else localStorage.removeItem(devLanguageKey);
	}
	return localStorage.getItem(devLanguageKey);
}

const dev = devLanguage();
const pseudo = dev === pseudoLanguage;

export const i18n = createInstance();

void i18n.use(initReactI18next).init({
	lng: pseudo ? pseudoLanguage : resolveLanguage(dev ? [dev] : preferredLanguages()),
	fallbackLng: sourceLanguage,
	supportedLngs: pseudo ? [...supportedLanguages, pseudoLanguage] : supportedLanguages,
	defaultNS: "common",
	ns: Object.keys(resources.en),
	resources: pseudo
		? {
				...resources,
				[pseudoLanguage]: Object.fromEntries(
					Object.entries(resources.en).map(([ns, c]) => [ns, pseudoCatalog(c as Catalog)]),
				),
			}
		: resources,
	initAsync: false,
	// React escapes what it renders.
	interpolation: { escapeValue: false, defaultVariables },
	react: { useSuspense: false },
});

// locale is what numbers, sizes and dates are written in: the active
// language, in the user's own region of it where they prefer one.
let currentLocale = sourceLanguage;
function updateLocale(language: string) {
	currentLocale = formattingLocale(preferredLanguages(), language);
	if (typeof document !== "undefined") document.documentElement.lang = language;
}
updateLocale(i18n.resolvedLanguage ?? sourceLanguage);
i18n.on("languageChanged", (lng) => updateLocale(i18n.resolvedLanguage ?? lng));

export function locale(): string {
	return currentLocale;
}
