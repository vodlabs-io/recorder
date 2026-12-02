// The languages the app has catalogs for. English is the source language: every
// message is written in it first, and it stands in for any message a
// translation lacks.
export const sourceLanguage = "en";
export const supportedLanguages: readonly string[] = [sourceLanguage];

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

// resolveLanguage picks the catalog for a user who prefers `preferred`, most
// preferred first (navigator.languages, or a single tag the user chose). Each
// preference is tried in turn against `supported`: the same language, script
// and region first, then the same language and script in another region. A
// preference no catalog can serve gives way to the next one, and English is
// the answer when none can.
export function resolveLanguage(
	preferred: readonly string[],
	supported: readonly string[] = supportedLanguages,
): string {
	const catalogs = supported.flatMap((tag) => {
		const s = subtags(tag);
		return s ? [{ tag, ...s }] : [];
	});
	for (const want of preferred) {
		const w = subtags(want);
		if (!w) continue;
		const sameScript = catalogs.filter((c) => c.language === w.language && c.script === w.script);
		const match = sameScript.find((c) => c.region === w.region) ?? sameScript[0];
		if (match) return match.tag;
	}
	return sourceLanguage;
}
