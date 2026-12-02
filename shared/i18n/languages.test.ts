import { describe, expect, test } from "bun:test";
import { formattingLocale, resolveLanguage } from "./languages";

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
