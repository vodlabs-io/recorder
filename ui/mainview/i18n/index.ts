// The UI's i18next instance, shared by the desktop webview and the Web UI.
// Importing this module initializes it in English; both entry points then
// wait on `i18nReady` (the user's catalog) before the first render.
import { createInstance } from "i18next";
import { initReactI18next } from "react-i18next";
import {
	defaultVariables,
	formattingLocale,
	languageFor,
	pseudoLanguage,
	sourceLanguage,
	supportedLanguages,
	systemLanguage,
	type LanguageChoice,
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

// English is bundled, so the first render never waits on it.
const resources = { en: { common, about, accounts, banners, cleanup, dashboard, dialogs, encoding, settings, sharing, streamer, update, vods } };
const namespaces = Object.keys(resources.en);

// Every other language's catalogs, one chunk per file, loaded when the language
// is first shown. Vite fills this in at build time; under `bun test` it stays
// empty and the UI speaks English.
type Loader = () => Promise<Catalog>;
let loaders: Record<string, Loader> = {};
try {
	loaders = import.meta.glob<Catalog>(
		["../../../shared/i18n/locales/*/*.json", "!../../../shared/i18n/locales/en/*.json", "!**/desktop.json"],
		{ import: "default" },
	);
} catch {
	// Not built by Vite.
}

function loaderFor(language: string, ns: string): Loader | undefined {
	return loaders[`../../../shared/i18n/locales/${language}/${ns}.json`];
}

// The languages the user's browser or OS prefers, most preferred first. The
// desktop app's webview reports only the first, so the host's full list
// replaces it once known (setSystemLanguages).
let systemLanguages: readonly string[] =
	typeof navigator === "undefined" ? [] : (navigator.languages ?? (navigator.language ? [navigator.language] : []));

// The language picked in Settings, kept with the client's other preferences
// (lib/preferences.ts) and read here directly, so the first render already
// uses it.
const prefsKey = "vodlabs-recorder-preferences";
function storedChoice(): LanguageChoice {
	try {
		const raw = typeof localStorage === "undefined" ? null : localStorage.getItem(prefsKey);
		const language = raw ? (JSON.parse(raw) as { language?: unknown }).language : undefined;
		return typeof language === "string" && language ? language : systemLanguage;
	} catch {
		return systemLanguage;
	}
}
let choice = storedChoice();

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

function wantedLanguage(): string {
	if (pseudo) return pseudoLanguage;
	return languageFor(dev ?? choice, systemLanguages);
}

export const i18n = createInstance();

void i18n.use(initReactI18next).init({
	lng: sourceLanguage,
	fallbackLng: sourceLanguage,
	supportedLngs: pseudo ? [...supportedLanguages, pseudoLanguage] : supportedLanguages,
	defaultNS: "common",
	ns: namespaces,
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

// loadCatalogs adds a language's catalogs to the instance, once. A file that
// fails to load leaves its messages in English.
const loaded = new Set<string>([sourceLanguage, pseudoLanguage]);
async function loadCatalogs(language: string): Promise<void> {
	if (loaded.has(language)) return;
	await Promise.all(
		namespaces.map(async (ns) => {
			const load = loaderFor(language, ns);
			if (!load) return;
			try {
				i18n.addResourceBundle(language, ns, await load(), true, true);
			} catch (err) {
				console.error(`loading the ${language} ${ns} catalog failed:`, err);
			}
		}),
	);
	loaded.add(language);
}

// show switches the UI to the language the current choice and system list
// resolve to, loading its catalogs first.
let shown: Promise<void> = Promise.resolve();
function show(): Promise<void> {
	const language = wantedLanguage();
	shown = shown.then(async () => {
		await loadCatalogs(language);
		if (language !== wantedLanguage()) return; // superseded while loading
		updateLocale(language);
		if (i18n.language !== language) await i18n.changeLanguage(language);
	});
	return shown;
}

// locale is what numbers, sizes and dates are written in: the active
// language, in the user's own region of it where they prefer one.
let currentLocale = sourceLanguage;
function updateLocale(language: string) {
	currentLocale = formattingLocale(systemLanguages, language);
	if (typeof document !== "undefined") document.documentElement.lang = language;
}

export function locale(): string {
	return currentLocale;
}

// i18nReady settles once the language the user sees on start is loaded and
// active; the entry points render after it.
export const i18nReady: Promise<void> = show();

// languageChoice is what the user picked in Settings, or "system".
export function languageChoice(): LanguageChoice {
	return choice;
}

// osLanguages is the system list the "system" choice follows.
export function osLanguages(): readonly string[] {
	return systemLanguages;
}

// setLanguageChoice shows the UI in a newly picked language (the caller
// stores the choice with the other preferences).
export function setLanguageChoice(next: LanguageChoice): Promise<void> {
	choice = next;
	return show();
}

// setSystemLanguages replaces the system list, when the desktop host reports
// the OS's full one.
export function setSystemLanguages(list: readonly string[]): Promise<void> {
	if (list.length === 0) return shown;
	systemLanguages = list;
	return show();
}
