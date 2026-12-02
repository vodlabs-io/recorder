// Checks a translation against the English catalog it translates. They run in
// `bun test` (catalogs.test.ts) over every catalog in shared/i18n/locales.

export type Catalog = { [key: string]: string | Catalog };

// flatten lists a catalog's messages by dotted key.
export function flatten(catalog: Catalog, prefix = ""): Map<string, string> {
	const out = new Map<string, string>();
	for (const [k, v] of Object.entries(catalog)) {
		const key = prefix ? `${prefix}.${k}` : k;
		if (typeof v === "string") out.set(key, v);
		else for (const [kk, vv] of flatten(v, key)) out.set(kk, vv);
	}
	return out;
}

const pluralSuffix = /_(zero|one|two|few|many|other)$/;

// pluralOf splits "files_one" into its message and plural category.
export function pluralOf(key: string): { base: string; category: Intl.LDMLPluralRule } | null {
	const m = pluralSuffix.exec(key);
	return m ? { base: key.slice(0, m.index), category: m[1] as Intl.LDMLPluralRule } : null;
}

// placeholders lists what a message must carry through translation: its
// {{variables}} (by name, without a format), $t() references and markup tags.
export function placeholders(text: string): string[] {
	const found = new Set<string>();
	for (const m of text.matchAll(/\{\{-?\s*([\w.]+)[^}]*\}\}/g)) found.add(`{{${m[1]}}}`);
	for (const m of text.matchAll(/\$t\(([^)]*)\)/g)) found.add(`$t(${m[1]})`);
	for (const m of text.matchAll(/<\/?\s*([\w-]+)\s*\/?>/g)) found.add(`<${m[1]}>`);
	return [...found].sort();
}

// checkPlaceholders reports each message of `translated` whose placeholders
// differ from the English one, and keys English doesn't have. A plural form is
// compared with English's "other" form, and may leave out {{count}}, as "one"
// often does ("a file").
export function checkPlaceholders(english: Catalog, translated: Catalog): string[] {
	const en = flatten(english);
	const errors: string[] = [];
	for (const [key, text] of flatten(translated)) {
		const plural = pluralOf(key);
		const source = en.get(key) ?? (plural ? en.get(`${plural.base}_other`) : undefined);
		if (source === undefined) {
			errors.push(`${key}: not in the English catalog`);
			continue;
		}
		const want = placeholders(source);
		const got = placeholders(text);
		const optional = plural ? ["{{count}}"] : [];
		const missing = want.filter((p) => !got.includes(p) && !optional.includes(p));
		const extra = got.filter((p) => !want.includes(p));
		if (missing.length || extra.length) {
			errors.push(
				`${key}: ${[...missing.map((p) => `lacks ${p}`), ...extra.map((p) => `adds ${p}`)].join(", ")}`,
			);
		}
	}
	return errors;
}

// checkPlurals reports each plural message `catalog` translates without every
// form `language` needs, per Intl.PluralRules: Spanish and Portuguese need
// "many", Japanese only "other".
export function checkPlurals(english: Catalog, catalog: Catalog, language: string): string[] {
	const needed = new Intl.PluralRules(language).resolvedOptions().pluralCategories;
	const keys = flatten(catalog);
	const bases = new Set<string>();
	for (const key of flatten(english).keys()) {
		const p = pluralOf(key);
		if (p) bases.add(p.base);
	}
	const errors: string[] = [];
	for (const base of bases) {
		const has = needed.filter((c) => keys.has(`${base}_${c}`));
		if (has.length === 0) continue;
		const missing = needed.filter((c) => !keys.has(`${base}_${c}`));
		if (missing.length) errors.push(`${base}: lacks ${missing.map((c) => `_${c}`).join(", ")}`);
	}
	return errors;
}

// HTML elements that take no content. <Trans> parses a message as HTML, so a
// tag named after one ends at once and drops what it wraps: such a name is
// only usable self-closing (<input/>).
const voidElements = new Set([
	"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr",
]);

// checkTags reports messages that wrap text in a tag named after a void element.
export function checkTags(catalog: Catalog): string[] {
	const errors: string[] = [];
	for (const [key, text] of flatten(catalog)) {
		for (const m of text.matchAll(/<\s*([\w-]+)\s*>/g)) {
			if (voidElements.has(m[1].toLowerCase())) {
				errors.push(`${key}: <${m[1]}> is an HTML void element and drops its content; name the tag otherwise`);
			}
		}
	}
	return errors;
}

// checkEmpty reports empty messages: i18next treats them as missing.
export function checkEmpty(catalog: Catalog): string[] {
	return [...flatten(catalog)].filter(([, v]) => v.trim() === "").map(([k]) => `${k}: empty`);
}
