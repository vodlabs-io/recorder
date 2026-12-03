import { expect, test } from "bun:test"
import { enUS } from "react-day-picker/locale/en-US"
import { sourceLanguage, supportedLanguages } from "@shared/i18n/languages"
import { dayPickerLocale } from "./day-picker"

test("every language with a catalog has its own calendar", () => {
  for (const language of supportedLanguages.filter((l) => l !== sourceLanguage)) {
    expect({ language, own: dayPickerLocale(language) !== enUS }).toEqual({ language, own: true })
  }
})
