import { describe, expect, test } from "bun:test";
import { parseAppleLanguages, posixLanguages } from "./host-languages";

describe("parseAppleLanguages", () => {
  test("reads the property list array in order", () => {
    expect(parseAppleLanguages('(\n    "en-US",\n    "pt-BR",\n    ja\n)\n')).toEqual(["en-US", "pt-BR", "ja"]);
    expect(parseAppleLanguages('(\n    "zh-Hant-TW"\n)')).toEqual(["zh-Hant-TW"]);
    expect(parseAppleLanguages("")).toEqual([]);
  });
});

describe("posixLanguages", () => {
  test("LANGUAGE first, then the locale variables", () => {
    expect(posixLanguages({ LANGUAGE: "pt_BR:en", LANG: "es_MX.UTF-8" })).toEqual(["pt-BR", "en", "es-MX"]);
  });

  test("skips C and POSIX and repeats", () => {
    expect(posixLanguages({ LC_ALL: "C", LANG: "de_DE.UTF-8@euro", LC_MESSAGES: "de_DE" })).toEqual(["de-DE"]);
    expect(posixLanguages({})).toEqual([]);
  });
});
