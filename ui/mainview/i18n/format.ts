// The shared Intl formatters, bound to the UI's active language. Components
// that call useTranslation re-render when it changes, and read the new one.
import * as f from "@shared/i18n/format";
import { i18n, locale } from ".";

export type { DateStyle } from "@shared/i18n/format";

export const formatNumber = (n: number, opts?: f.NumberOptions) => f.formatNumber(n, locale(), opts);
export const formatBytes = (bytes: number, opts?: f.SizeOptions) => f.formatBytes(bytes, locale(), opts);
export const formatSpeed = (bytesPerSec: number) => f.formatSpeed(bytesPerSec, locale());
export const formatDuration = (sec: number) => f.formatDuration(sec, locale());
export const formatMediaLength = (sec: number, pad?: boolean | "seconds") => f.formatMediaLength(sec, locale(), pad);
export const formatPercent = (percent: number) => f.formatPercent(percent, locale());
export const formatElapsed = (sec: number) => f.formatElapsed(sec, locale());
export const formatCountdown = (sec: number) => f.formatCountdown(sec, locale());
export const formatUnit = (
  n: number,
  unit: Parameters<typeof f.formatUnit>[1],
  display?: Parameters<typeof f.formatUnit>[3],
) => f.formatUnit(n, unit, locale(), display);
// formatAge renders how long ago something was as narrow as a table cell
// wants: "3y", "2mo", "1w", "4d", "5h", "3m", "10s". The units are catalog
// messages, not Intl's narrow units, which differ between ICU builds (a month
// is "2m", like a minute, in some).
export function formatAge(sec: number): string {
  const [unit, count] = f.ageUnit(sec)
  switch (unit) {
    case "year":
      return i18n.t("common:age.year", { count })
    case "month":
      return i18n.t("common:age.month", { count })
    case "week":
      return i18n.t("common:age.week", { count })
    case "day":
      return i18n.t("common:age.day", { count })
    case "hour":
      return i18n.t("common:age.hour", { count })
    case "minute":
      return i18n.t("common:age.minute", { count })
    case "second":
      return i18n.t("common:age.second", { count })
  }
}
export const formatDate = (value: Date | string | number, style?: f.DateStyle) =>
	f.formatDate(value, locale(), style);
export const formatList = (items: string[], type?: Intl.ListFormatType) =>
	f.formatList(items, locale(), type);
