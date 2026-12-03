import { describe, expect, test } from "bun:test";
import { formattingLocale, languageFor, languageName, resolveLanguage, systemLanguage } from "./languages";

// The candidate languages, so matching is tested before any of them ships.
const candidates = ["en", "zh-Hans", "ja", "ko", "es", "pt-BR"];

describe("resolveLanguage", () => {
	test("English when nothing else is supported", () => {
		expect(resolveLanguage(["ja-JP", "de"])).toBe("en");
		expect(resolveLanguage([])).toBe("en");
	});

	test("a regional tag finds its language", () => {
		expect(resolveLanguage(["ja-JP"], candidates)).toBe("ja");
		expect(resolveLanguage(["es-MX"], candidates)).toBe("es");
		expect(resolveLanguage(["ko-KR"], candidates)).toBe("ko");
	});

	test("Chinese matches by script, not by language alone", () => {
		expect(resolveLanguage(["zh-CN"], candidates)).toBe("zh-Hans");
		expect(resolveLanguage(["zh"], candidates)).toBe("zh-Hans");
		expect(resolveLanguage(["zh-SG"], candidates)).toBe("zh-Hans");
		expect(resolveLanguage(["zh-TW"], candidates)).toBe("en");
		expect(resolveLanguage(["zh-HK", "ja"], candidates)).toBe("ja");
	});

	test("another region of the same language beats the next preference", () => {
		expect(resolveLanguage(["pt-PT", "en"], candidates)).toBe("pt-BR");
		expect(resolveLanguage(["pt"], candidates)).toBe("pt-BR");
	});

	test("an exact region wins over the first catalog of the language", () => {
		expect(resolveLanguage(["pt-PT"], ["pt-BR", "pt-PT"])).toBe("pt-PT");
	});

	test("preferences are tried in order, skipping malformed tags", () => {
		expect(resolveLanguage(["de-DE", "ko", "ja"], candidates)).toBe("ko");
		expect(resolveLanguage(["not a tag", "es"], candidates)).toBe("es");
	});
});

describe("formattingLocale", () => {
	test("keeps the regional English a user prefers", () => {
		expect(formattingLocale(["en-GB", "de"], "en")).toBe("en-GB");
		expect(formattingLocale(["de-DE", "en-US"], "en")).toBe("en-US");
	});

	test("the language itself when no preference matches it", () => {
		expect(formattingLocale(["de-DE"], "en")).toBe("en");
		expect(formattingLocale([], "en")).toBe("en");
	});

	test("never crosses scripts", () => {
		expect(formattingLocale(["zh-TW", "zh-CN"], "zh-Hans")).toBe("zh-CN");
		expect(formattingLocale(["pt-PT"], "pt-BR")).toBe("pt-PT");
	});
});

describe("languageFor", () => {
	const supported = ["en", "es", "pt-BR"];

	test("system follows the OS list", () => {
		expect(languageFor(systemLanguage, ["ja-JP", "es-MX"], supported)).toBe("es");
		expect(languageFor(systemLanguage, ["de"], supported)).toBe("en");
	});

	test("a choice wins over the OS, and gives way to it when no catalog serves it", () => {
		expect(languageFor("pt-BR", ["es-MX"], supported)).toBe("pt-BR");
		expect(languageFor("en", ["es-MX"], supported)).toBe("en");
		expect(languageFor("ja", ["es-MX"], supported)).toBe("es");
	});
});

describe("languageName", () => {
	test("names a language in itself, capitalized", () => {
		expect(languageName("es")).toBe("Español");
		expect(languageName("en")).toBe("English");
		expect(languageName("pt-BR")).toStartWith("Português");
	});

	test("the tag when it is not a language", () => {
		expect(languageName("not a tag")).toBe("not a tag");
	});
});
