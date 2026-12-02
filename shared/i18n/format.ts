// Locale-aware formatting through Intl, so numbers and units follow the
// display language without catalog strings of their own.

type DurationUnit = "day" | "hour" | "minute" | "second";

// formatDuration renders seconds as the two coarsest units that matter ("3d 4h",
// "2h 0m", "5m", "45s" in English), so a span of weeks doesn't print a minute
// count nobody reads. Units are narrow: "3日4時間" in Japanese. Built from
// NumberFormat units and a unit list rather than Intl.DurationFormat, whose
// output differs between runtimes.
export function formatDuration(totalSec: number, locale: string): string {
	const s = Math.max(0, Math.floor(totalSec));
	const d = Math.floor(s / 86400);
	const h = Math.floor(s / 3600) % 24;
	const m = Math.floor(s / 60) % 60;
	const parts: [DurationUnit, number][] =
		d > 0 ? [["day", d], ["hour", h]]
		: h > 0 ? [["hour", h], ["minute", m]]
		: m > 0 ? [["minute", m]]
		: [["second", s]];
	return new Intl.ListFormat(locale, { type: "unit", style: "narrow" }).format(
		parts.map(([unit, n]) =>
			new Intl.NumberFormat(locale, { style: "unit", unit, unitDisplay: "narrow" }).format(n),
		),
	);
}
