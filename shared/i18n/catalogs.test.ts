import { describe, expect, test } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { checkEmpty, checkPlaceholders, checkPlurals, checkTags, placeholders, type Catalog } from "./catalog";
import { pseudoCatalog, pseudoText } from "./pseudo";
import { sourceLanguage } from "./languages";

const root = join(import.meta.dir, "locales");

function load(language: string): Map<string, Catalog> {
	const dir = join(root, language);
	return new Map(
		readdirSync(dir)
			.filter((f) => f.endsWith(".json"))
			.map((f) => [f.replace(/\.json$/, ""), JSON.parse(readFileSync(join(dir, f), "utf8")) as Catalog]),
	);
}

const english = load(sourceLanguage);
const translations = readdirSync(root).filter((l) => l !== sourceLanguage);

describe("catalogs", () => {
	test("English has every plural form English needs, no empty message and no void tag", () => {
		for (const [ns, catalog] of english) {
			const errors = [...checkPlurals(catalog, catalog, "en"), ...checkEmpty(catalog), ...checkTags(catalog)];
			expect({ ns, errors }).toEqual({
				ns,
				errors: [],
			});
		}
	});

	for (const language of translations) {
		test(`${language} matches English`, () => {
			for (const [ns, catalog] of load(language)) {
				const en = english.get(ns);
				expect(en).toBeDefined();
				const errors = [
					...checkPlaceholders(en!, catalog),
					...checkPlurals(en!, catalog, language),
					...checkEmpty(catalog),
					...checkTags(catalog),
				];
				expect({ ns, errors }).toEqual({ ns, errors: [] });
			}
		});
	}
});

describe("checkPlaceholders", () => {
	const en: Catalog = {
		saved: "Saved {{name}} to <code>{{path}}</code>.",
		files_one: "{{count}} file",
		files_other: "{{count}} files",
	};

	test("passes a faithful translation", () => {
		const pt: Catalog = {
			saved: "{{name}} salvo em <code>{{path}}</code>.",
			files_one: "um arquivo",
			files_many: "{{count, number}} de arquivos",
			files_other: "{{count}} arquivos",
		};
		expect(checkPlaceholders(en, pt)).toEqual([]);
	});

	test("reports a renamed variable, a lost tag and an unknown key", () => {
		const bad: Catalog = { saved: "Guardado {{nombre}} en {{path}}.", gone: "x" };
		expect(checkPlaceholders(en, bad)).toEqual([
			"saved: lacks <code>, lacks {{name}}, adds {{nombre}}",
			"gone: not in the English catalog",
		]);
	});

	test("reads variables with formats and unescaped variables by name", () => {
		expect(placeholders("{{count, number}} of {{- path}}")).toEqual(["{{count}}", "{{path}}"]);
	});
});

describe("checkPlurals", () => {
	const en: Catalog = { files_one: "{{count}} file", files_other: "{{count}} files", title: "Files" };

	test("Spanish and Portuguese need many", () => {
		const es: Catalog = { files_one: "{{count}} archivo", files_other: "{{count}} archivos" };
		expect(checkPlurals(en, es, "es")).toEqual(["files: lacks _many"]);
		expect(checkPlurals(en, { ...es, files_many: "{{count}} de archivos" }, "es")).toEqual([]);
		expect(checkPlurals(en, es, "pt-BR")).toEqual(["files: lacks _many"]);
	});

	test("Japanese needs only other; an untranslated message is not checked", () => {
		expect(checkPlurals(en, { files_other: "{{count}} 件" }, "ja")).toEqual([]);
		expect(checkPlurals(en, { title: "Arquivos" }, "pt-BR")).toEqual([]);
	});
});

describe("checkTags", () => {
	test("a void element name is only usable self-closing", () => {
		expect(checkTags({ ok: "Older than <input/> days", bad: "See the <link>archive</link>" })).toEqual([
			"bad: <link> is an HTML void element and drops its content; name the tag otherwise",
		]);
	});
});

describe("pseudo-locale", () => {
	test("accents and lengthens text but keeps what code fills in", () => {
		expect(pseudoText("Save")).toBe("[Šáṽé ··]");
		expect(pseudoText("Open <code>{{path}}</code>")).toBe("[Óþéñ <code>{{path}}</code> ··]");
		for (const [ns, catalog] of english) {
			expect({ ns, errors: checkPlaceholders(catalog, pseudoCatalog(catalog)) }).toEqual({ ns, errors: [] });
		}
	});
});
