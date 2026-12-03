// Lists the English messages each translation lacks, so a translator knows what
// to add: `bun run i18n:missing [language…]`. A lacking message shows in
// English, so this is a to-do list, not a CI check. A plural message counts
// as present when it has any form.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { flatten, pluralOf, type Catalog } from "../shared/i18n/catalog";
import { sourceLanguage, supportedLanguages } from "../shared/i18n/languages";

const root = join(import.meta.dir, "..", "shared", "i18n", "locales");

function messages(language: string, ns: string): Set<string> {
	try {
		const catalog = JSON.parse(readFileSync(join(root, language, `${ns}.json`), "utf8")) as Catalog;
		return new Set([...flatten(catalog).keys()].map((key) => pluralOf(key)?.base ?? key));
	} catch {
		return new Set();
	}
}

const namespaces = readdirSync(join(root, sourceLanguage)).map((f) => f.replace(/\.json$/, ""));
const languages = process.argv.slice(2).length
	? process.argv.slice(2)
	: supportedLanguages.filter((l) => l !== sourceLanguage);

let missing = 0;
for (const language of languages) {
	for (const ns of namespaces) {
		const have = messages(language, ns);
		for (const key of messages(sourceLanguage, ns)) {
			if (have.has(key)) continue;
			console.log(`${language} ${ns}:${key}`);
			missing++;
		}
	}
}
console.log(missing ? `${missing} messages missing` : "Nothing missing.");
