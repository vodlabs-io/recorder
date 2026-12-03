import { expect, test } from "bun:test";
import { supportedLanguages } from "../../../shared/i18n/languages";
import { desktopCatalogs, i18n, setLanguageChoice } from "./i18n";

test("the host bundles a catalog for every supported language", () => {
  expect(Object.keys(desktopCatalogs).sort()).toEqual([...supportedLanguages].sort());
});

test("a language chosen in Settings changes the host's text", async () => {
  const t = i18n.getFixedT(null, "desktop");
  expect(await setLanguageChoice("es")).toBe(true);
  expect(t("menu.copy")).toBe("Copiar");
  expect(await setLanguageChoice("es")).toBe(false);
  expect(await setLanguageChoice("pt-BR")).toBe(true);
  expect(t("tray.recording", { count: 2 })).toBe("2 gravando");
  await setLanguageChoice("en");
  expect(t("menu.copy")).toBe("Copy");
});
