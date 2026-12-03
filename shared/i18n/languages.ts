// The languages the app has catalogs for. English is the source language: every
// message is written in it first, and it stands in for any message a
// translation lacks.
export const sourceLanguage = "en";
export const supportedLanguages: readonly string[] = [sourceLanguage, "es", "pt-BR"];

// The parts of a tag that decide whether one catalog serves another: Chinese in
// Traditional script (zh-TW) can't be served by a Simplified catalog (zh-Hans),
// while Mexican Spanish can be served by "es".
function subtags(tag: string): { language: string; script: string; region: string } | null {
	try {
		const l = new Intl.Locale(tag).maximize();
		return { language: l.language, script: l.script ?? "", region: l.region ?? "" };
	} catch {
		return null;
	}
}

// match finds the catalog in `supported` that serves `want`: the same
// language, script and region first, then the same language and script in
// another region.
function match(want: string, supported: readonly string[]): string | null {
	const w = subtags(want);
	if (!w) return null;
	const sameScript = supported.flatMap((tag) => {
		const c = subtags(tag);
		return c && c.language === w.language && c.script === w.script ? [{ tag, ...c }] : [];
	});
	return (sameScript.find((c) => c.region === w.region) ?? sameScript[0])?.tag ?? null;
}

// resolveLanguage picks the catalog for a user who prefers `preferred`, most
// preferred first (navigator.languages, or a single tag the user chose). Each
// preference is tried in turn against `supported`; one no catalog can serve
// gives way to the next, and English is the answer when none can.
export function resolveLanguage(
	preferred: readonly string[],
	supported: readonly string[] = supportedLanguages,
): string {
	for (const want of preferred) {
		const tag = match(want, supported);
		if (tag) return tag;
	}
	return sourceLanguage;
}

// A language the user picked in Settings, or "system" to follow the OS.
export type LanguageChoice = string;
export const systemLanguage: LanguageChoice = "system";

// languageFor is the catalog shown to a user who chose `choice`, with
// `system` the OS's languages, most preferred first. A chosen language no
// catalog serves gives way to the system's.
export function languageFor(
	choice: LanguageChoice,
	system: readonly string[],
	supported: readonly string[] = supportedLanguages,
): string {
	return resolveLanguage(choice === systemLanguage ? system : [choice, ...system], supported);
}

// languageName is a language's name in that language, as a language list shows
// it: "Español", "Português (Brasil)". `tag` itself when the runtime has no name.
export function languageName(tag: string, inLanguage: string = tag): string {
	try {
		const name = new Intl.DisplayNames([inLanguage], { type: "language" }).of(tag);
		if (!name) return tag;
		return name.charAt(0).toLocaleUpperCase(inLanguage) + name.slice(1);
	} catch {
		return tag;
	}
}

// formattingLocale is the locale numbers and dates are written in for a user
// shown `language`: their first preference that the same catalog serves, so
// British English keeps its 24-hour clock, or else the language itself.
export function formattingLocale(preferred: readonly string[], language: string): string {
	return preferred.find((want) => match(want, [language]) === language) ?? language;
}

// defaultVariables are the names every message can use without the caller
// passing them: product names, which are never translated.
export const defaultVariables = { app: "VodLabs Recorder", brand: "VodLabs", site: "vod.garden" };

// pseudoLanguage is a development-only English, accented and lengthened, that
// shows which text is not in a catalog yet and which labels clip.
export const pseudoLanguage = "en-XA";
