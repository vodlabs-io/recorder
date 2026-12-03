// The date picker's locale for each language with a catalog: its month and
// weekday names and first day of the week. By language, not region, so every
// English user keeps the same calendar.
import type { DayPickerLocale } from "react-day-picker"
import { enUS } from "react-day-picker/locale/en-US"
import { es } from "react-day-picker/locale/es"
import { ptBR } from "react-day-picker/locale/pt-BR"

const locales: Record<string, DayPickerLocale> = { en: enUS, es, "pt-BR": ptBR }

export function dayPickerLocale(language: string): DayPickerLocale {
  return locales[language] ?? enUS
}
