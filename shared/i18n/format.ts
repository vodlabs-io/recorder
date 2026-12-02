// Locale-aware formatting through Intl, so numbers, units and dates follow the
// display language without catalog strings of their own. Every function takes
// the locale to format for; the UI and the desktop host each bind their own.

type DurationUnit = "day" | "hour" | "minute" | "second";

// Formatters are cached: list rows and timers format many values per render.
const cache = new Map<string, Intl.NumberFormat>();
function numberFormat(locale: string, options: Intl.NumberFormatOptions): Intl.NumberFormat {
	const key = `${locale}|${JSON.stringify(options)}`;
	let f = cache.get(key);
	if (!f) {
		f = new Intl.NumberFormat(locale, options);
		cache.set(key, f);
	}
	return f;
}

function unitFormat(locale: string, unit: string, extra: Intl.NumberFormatOptions = {}): Intl.NumberFormat {
	return numberFormat(locale, { style: "unit", unit, unitDisplay: "narrow", ...extra });
}

export interface NumberOptions {
	// Exactly this many decimals; by default as many as the number has, up to 3.
	fractionDigits?: number;
	// Whether thousands are grouped ("1,234"). Default true.
	grouping?: boolean;
}

// formatNumber renders a plain number.
export function formatNumber(n: number, locale: string, { fractionDigits, grouping = true }: NumberOptions = {}): string {
	return numberFormat(locale, {
		useGrouping: grouping,
		...(fractionDigits === undefined
			? {}
			: { minimumFractionDigits: fractionDigits, maximumFractionDigits: fractionDigits }),
	}).format(n);
}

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
	return unitList(locale, parts.map(([unit, n]) => unitFormat(locale, unit).format(n)));
}

function unitList(locale: string, parts: string[]): string {
	return new Intl.ListFormat(locale, { type: "unit", style: "narrow" }).format(parts);
}

// formatMediaLength renders a recording's length to the second where that
// matters: "1h 05m", "5m 07s", "45s". The second unit is zero-padded so a
// column of lengths lines up.
// pad false leaves both unpadded ("5m 7s"), "seconds" pads only seconds
// ("1h 5m", "5m 07s").
export function formatMediaLength(totalSec: number, locale: string, pad: boolean | "seconds" = true): string {
	const s = Math.max(0, Math.round(totalSec));
	const h = Math.floor(s / 3600);
	const m = Math.floor((s % 3600) / 60);
	const padded = (unit: DurationUnit, n: number) =>
		unitFormat(locale, unit, pad === true || (pad === "seconds" && unit === "second") ? { minimumIntegerDigits: 2 } : {}).format(n);
	if (h > 0) return unitList(locale, [unitFormat(locale, "hour").format(h), padded("minute", m)]);
	if (m > 0) return unitList(locale, [unitFormat(locale, "minute").format(m), padded("second", s % 60)]);
	return unitFormat(locale, "second").format(s);
}

// formatPercent renders a percentage given from 0 to 100, without decimals:
// "45%".
export function formatPercent(percent: number, locale: string): string {
	return numberFormat(locale, { style: "percent", maximumFractionDigits: 0 }).format(Math.floor(percent) / 100);
}

// formatElapsed renders a running time as a clock: "1:02:03", "0:00:45".
export function formatElapsed(totalSec: number, locale: string): string {
	const s = Math.max(0, Math.floor(totalSec));
	const two = numberFormat(locale, { minimumIntegerDigits: 2, useGrouping: false });
	const hours = numberFormat(locale, { useGrouping: false }).format(Math.floor(s / 3600));
	return `${hours}:${two.format(Math.floor((s % 3600) / 60))}:${two.format(s % 60)}`;
}

// formatUnit renders a number in one unit, narrow by default: "3d", "5h".
export function formatUnit(
	n: number,
	unit: DurationUnit | "week" | "month" | "year",
	locale: string,
	display: "narrow" | "short" | "long" = "narrow",
): string {
	return unitFormat(locale, unit, { unitDisplay: display }).format(n);
}

// formatCountdown renders time left as a clock without empty hours: "5:07",
// or "1:02:03" from an hour up.
export function formatCountdown(totalSec: number, locale: string): string {
	const s = Math.max(0, Math.floor(totalSec));
	if (s >= 3600) return formatElapsed(s, locale);
	const two = numberFormat(locale, { minimumIntegerDigits: 2, useGrouping: false });
	return `${numberFormat(locale, { useGrouping: false }).format(Math.floor(s / 60))}:${two.format(s % 60)}`;
}

export type AgeUnit = "year" | "month" | "week" | "day" | "hour" | "minute" | "second";

// ageUnit picks how long ago something was in its one coarsest unit. Months
// are 30 days and years 365.
export function ageUnit(totalSec: number): [AgeUnit, number] {
	const s = Math.max(0, Math.floor(totalSec));
	const days = Math.floor(s / 86400);
	return days >= 365 ? ["year", Math.floor(days / 365)]
		: days >= 30 ? ["month", Math.floor(days / 30)]
		: days >= 7 ? ["week", Math.floor(days / 7)]
		: days > 0 ? ["day", days]
		: s >= 3600 ? ["hour", Math.floor(s / 3600)]
		: s >= 60 ? ["minute", Math.floor(s / 60)]
		: ["second", s];
}

// Sizes are binary (1 KB is 1024 bytes) and read B, KB, MB, GB and TB, written
// with the locale's own symbol for a byte where it has one ("Ko", "Go" in
// French) and its number and unit order.
const sizePrefixes = ["", "K", "M", "G", "T"] as const;
const sizeUnits = ["byte", "kilobyte", "megabyte", "gigabyte", "terabyte"] as const;

export interface SizeOptions {
	// From this value up a size drops its decimal: 10 gives "9.5 MB" and
	// "15 MB", 100 gives "15.0 MB". Default 10.
	wholeFrom?: number;
	// Whether a count under 1 KB is always whole ("512 B"). Default true.
	wholeBytes?: boolean;
}

function sizeString(locale: string, index: number, perSecond: boolean, n: number, digits: number): string {
	const number = numberFormat(locale, {
		minimumFractionDigits: digits,
		maximumFractionDigits: digits,
		useGrouping: false,
	}).format(n);
	// The locale's megabyte pattern ("1 MB", "1 Mo", "1 MB/秒") gives the
	// order, the spacing and the byte symbol; its "M" is swapped for the prefix.
	const parts = numberFormat(locale, {
		style: "unit",
		unit: perSecond ? "megabyte-per-second" : "megabyte",
		unitDisplay: "short",
	}).formatToParts(1);
	const symbol = parts.find((p) => p.type === "unit")?.value ?? "";
	if (!symbol.startsWith("M") || symbol.length < 2) {
		// A script without a Latin "M" (МБ): the locale's own unit names.
		const unit = sizeUnits[index] + (perSecond ? "-per-second" : "");
		return numberFormat(locale, {
			style: "unit",
			unit,
			unitDisplay: "short",
			minimumFractionDigits: digits,
			maximumFractionDigits: digits,
			useGrouping: false,
		}).format(n);
	}
	let out = "";
	let numberDone = false;
	for (const p of parts) {
		if (p.type === "unit") out += sizePrefixes[index] + symbol.slice(1);
		else if (p.type === "literal") out += p.value;
		else if (!numberDone) {
			out += number;
			numberDone = true;
		}
	}
	return out;
}

function scaleBytes(bytes: number): [number, number] {
	let v = Math.max(0, bytes || 0);
	let i = 0;
	while (v >= 1024 && i < sizePrefixes.length - 1) {
		v /= 1024;
		i++;
	}
	return [v, i];
}

function size(bytes: number, locale: string, perSecond: boolean, opts: SizeOptions): string {
	const { wholeFrom = 10, wholeBytes = true } = opts;
	const [v, i] = scaleBytes(bytes);
	const digits = v >= wholeFrom || (i === 0 && wholeBytes) ? 0 : 1;
	return sizeString(locale, i, perSecond, v, digits);
}

// formatBytes renders a byte count: "0 B", "512 B", "1.5 KB", "15 GB".
export function formatBytes(bytes: number, locale: string, opts: SizeOptions = {}): string {
	return size(bytes, locale, false, opts);
}

// formatSpeed renders a byte rate: "0 B/s", "1.5 MB/s".
export function formatSpeed(bytesPerSec: number, locale: string): string {
	return size(bytesPerSec, locale, true, {});
}

// The date and time shapes the app shows. Each is a set of Intl options, so a
// shape reads naturally in every language: "Dec 1, 2026, 3:04 PM" in English
// is "1 de dez. de 2026, 15:04" in Brazilian Portuguese.
export const dateStyles = {
	// Day and time of a recording or event.
	dateTime: { year: "numeric", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" },
	// The locale's default numeric date ("12/1/2026").
	date: {},
	// The locale's default numeric date and time to the second.
	dateTimeFull: { year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric" },
	// A medium date with a short time ("Dec 1, 2026, 3:04 PM").
	dateTimeMedium: { dateStyle: "medium", timeStyle: "short" },
	time: { hour: "numeric", minute: "2-digit" },
	// A time with a two-digit hour ("03:04 PM"), for columns of times.
	clock: { hour: "2-digit", minute: "2-digit" },
	monthDayClock: { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" },
	weekday: { weekday: "short" },
	monthDay: { month: "short", day: "numeric" },
	monthDayYear: { month: "short", day: "numeric", year: "numeric" },
	weekdayMonthDay: { weekday: "short", month: "short", day: "numeric" },
	weekdayMonthDayYear: { weekday: "short", month: "short", day: "numeric", year: "numeric" },
} satisfies Record<string, Intl.DateTimeFormatOptions>;

export type DateStyle = keyof typeof dateStyles;

const dateCache = new Map<string, Intl.DateTimeFormat>();

// formatDate renders a date in one of the app's shapes. Unparseable input
// gives "".
export function formatDate(value: Date | string | number, locale: string, style: DateStyle = "dateTime"): string {
	const d = value instanceof Date ? value : new Date(value);
	if (isNaN(d.getTime())) return "";
	const key = `${locale}|${style}`;
	let f = dateCache.get(key);
	if (!f) {
		f = new Intl.DateTimeFormat(locale, dateStyles[style] as Intl.DateTimeFormatOptions);
		dateCache.set(key, f);
	}
	return f.format(d);
}

// formatList joins items as the locale does in running text: "a, b, and c".
// "unit" joins with commas alone: "a, b, c".
export function formatList(items: string[], locale: string, type: Intl.ListFormatType = "conjunction"): string {
	return new Intl.ListFormat(locale, { type, style: "long" }).format(items);
}
