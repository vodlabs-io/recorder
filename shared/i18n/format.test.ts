import { describe, expect, test } from "bun:test";
import {
	dateStyles,
	ageUnit,
	formatBytes,
	formatCountdown,
	formatDate,
	formatDuration,
	formatElapsed,
	formatList,
	formatMediaLength,
	formatNumber,
	formatPercent,
	formatSpeed,
	formatUnit,
	type DateStyle,
} from "./format";

// English is pinned to the exact text the app showed before it formatted
// through Intl. Other locales are pinned only where every ICU build tested
// agrees (Korean, Chinese, Brazilian Portuguese numbers); Japanese and Spanish
// narrow units vary between builds.

describe("formatDuration", () => {
	test("English keeps the two coarsest units", () => {
		expect(formatDuration(3 * 86400 + 4 * 3600 + 59, "en")).toBe("3d 4h");
		expect(formatDuration(2 * 3600, "en")).toBe("2h 0m");
		expect(formatDuration(5 * 60 + 7, "en")).toBe("5m");
		expect(formatDuration(45, "en")).toBe("45s");
	});

	test("never negative or fractional", () => {
		expect(formatDuration(-5, "en")).toBe("0s");
		expect(formatDuration(59.9, "en")).toBe("59s");
	});

	test("units follow the locale", () => {
		expect(formatDuration(3 * 86400 + 4 * 3600, "ko")).toBe("3일 4시간");
		expect(formatDuration(5 * 60, "ko")).toBe("5분");
		expect(formatDuration(2 * 3600, "zh-Hans")).toBe("2小时0分钟");
	});
});

describe("formatMediaLength", () => {
	test("English pads the second unit", () => {
		expect(formatMediaLength(3600 + 5 * 60 + 9, "en")).toBe("1h 05m");
		expect(formatMediaLength(12 * 3600, "en")).toBe("12h 00m");
		expect(formatMediaLength(5 * 60 + 7, "en")).toBe("5m 07s");
		expect(formatMediaLength(45.4, "en")).toBe("45s");
		expect(formatMediaLength(59.6, "en")).toBe("1m 00s");
		expect(formatMediaLength(5 * 60 + 7, "en", false)).toBe("5m 7s");
		expect(formatMediaLength(3600 + 5 * 60, "en", false)).toBe("1h 5m");
		expect(formatMediaLength(3600 + 5 * 60, "en", "seconds")).toBe("1h 5m");
		expect(formatMediaLength(5 * 60 + 7, "en", "seconds")).toBe("5m 07s");
	});
});

describe("formatElapsed", () => {
	test("English is a clock", () => {
		expect(formatElapsed(0, "en")).toBe("0:00:00");
		expect(formatElapsed(3723, "en")).toBe("1:02:03");
		expect(formatElapsed(100 * 3600, "en")).toBe("100:00:00");
		expect(formatElapsed(-3, "en")).toBe("0:00:00");
	});
});

describe("formatUnit", () => {
	test("English narrow and long", () => {
		expect(formatUnit(3, "day", "en")).toBe("3d");
		expect(formatUnit(5, "hour", "en")).toBe("5h");
		expect(formatUnit(12, "minute", "en")).toBe("12m");
		expect(formatUnit(2, "minute", "en", "long")).toBe("2 minutes");
	});
});

describe("formatCountdown", () => {
	test("English drops empty hours", () => {
		expect(formatCountdown(307, "en")).toBe("5:07");
		expect(formatCountdown(0, "en")).toBe("0:00");
		expect(formatCountdown(3723, "en")).toBe("1:02:03");
	});
});

describe("ageUnit", () => {
	test("the one coarsest unit", () => {
		const day = 86400;
		expect(ageUnit(400 * day)).toEqual(["year", 1]);
		expect(ageUnit(65 * day)).toEqual(["month", 2]);
		expect(ageUnit(13 * day)).toEqual(["week", 1]);
		expect(ageUnit(4 * day)).toEqual(["day", 4]);
		expect(ageUnit(5 * 3600 + 59)).toEqual(["hour", 5]);
		expect(ageUnit(3 * 60 + 1)).toEqual(["minute", 3]);
		expect(ageUnit(-3)).toEqual(["second", 0]);
	});
});

describe("formatBytes", () => {
	test("English as the app has always written sizes", () => {
		expect(formatBytes(0, "en")).toBe("0 B");
		expect(formatBytes(-1, "en")).toBe("0 B");
		expect(formatBytes(512, "en")).toBe("512 B");
		expect(formatBytes(1536, "en")).toBe("1.5 KB");
		expect(formatBytes(15 * 1024, "en")).toBe("15 KB");
		expect(formatBytes(1023.4 * 1024, "en")).toBe("1023 KB");
		expect(formatBytes(1.25 * 1024 ** 3, "en")).toBe("1.3 GB");
		expect(formatBytes(3 * 1024 ** 4, "en")).toBe("3.0 TB");
		expect(formatBytes(5000 * 1024 ** 4, "en")).toBe("5000 TB");
	});

	test("one decimal up to 100 when asked", () => {
		const opts = { wholeFrom: 100, wholeBytes: false };
		expect(formatBytes(50, "en", opts)).toBe("50.0 B");
		expect(formatBytes(15 * 1024 ** 3, "en", opts)).toBe("15.0 GB");
		expect(formatBytes(150 * 1024 ** 2, "en", opts)).toBe("150 MB");
	});

	test("numbers and symbols follow the locale", () => {
		// French spaces vary between a no-break and a narrow no-break space.
		const spaced = (s: string) => s.replace(/\s/g, " ");
		expect(formatBytes(1.5 * 1024 ** 3, "pt-BR")).toBe("1,5 GB");
		expect(spaced(formatBytes(1.5 * 1024 ** 3, "fr"))).toBe("1,5 Go");
		expect(spaced(formatBytes(512, "fr"))).toBe("512 o");
	});
});

describe("formatSpeed", () => {
	test("English", () => {
		expect(formatSpeed(0, "en")).toBe("0 B/s");
		expect(formatSpeed(2.5 * 1024 ** 2, "en")).toBe("2.5 MB/s");
		expect(formatSpeed(300 * 1024, "en")).toBe("300 KB/s");
	});
});

describe("formatPercent", () => {
	test("whole percent, rounded down", () => {
		expect(formatPercent(45.9, "en")).toBe("45%");
		expect(formatPercent(100, "en")).toBe("100%");
	});
});

describe("formatNumber", () => {
	test("groups and fixes decimals per locale", () => {
		expect(formatNumber(1234567, "en")).toBe("1,234,567");
		expect(formatNumber(1.25, "en", { fractionDigits: 1 })).toBe("1.3");
		expect(formatNumber(1234, "en", { grouping: false })).toBe("1234");
		expect(formatNumber(1234.5, "pt-BR", { fractionDigits: 1 })).toBe("1.234,5");
	});
});

describe("formatList", () => {
	test("English", () => {
		expect(formatList(["a", "b", "c"], "en")).toBe("a, b, and c");
		expect(formatList(["a", "b"], "en", "unit")).toBe("a, b");
		expect(formatList(["a", "b", "c"], "en", "unit")).toBe("a, b, c");
	});
});

describe("formatDate", () => {
	// The shapes the app built with toLocale*(undefined, options), which a
	// system set to US English rendered as en-US does.
	const d = new Date(2026, 11, 1, 15, 4, 5);
	const before: Record<DateStyle, () => string> = {
		dateTime: () =>
			d.toLocaleString("en-US", { year: "numeric", month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }),
		date: () => d.toLocaleDateString("en-US"),
		dateTimeFull: () => d.toLocaleString("en-US"),
		dateTimeMedium: () => d.toLocaleString("en-US", { dateStyle: "medium", timeStyle: "short" }),
		time: () => d.toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" }),
		clock: () => d.toLocaleTimeString("en-US", { hour: "2-digit", minute: "2-digit" }),
		monthDayClock: () => d.toLocaleString("en-US", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }),
		weekday: () => d.toLocaleDateString("en-US", { weekday: "short" }),
		monthDay: () => d.toLocaleDateString("en-US", { month: "short", day: "numeric" }),
		monthDayYear: () => d.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric" }),
		weekdayMonthDay: () => d.toLocaleDateString("en-US", { weekday: "short", month: "short", day: "numeric" }),
		weekdayMonthDayYear: () =>
			d.toLocaleDateString("en-US", { weekday: "short", month: "short", day: "numeric", year: "numeric" }),
	};

	test("every shape reads as it did in US English", () => {
		for (const style of Object.keys(dateStyles) as DateStyle[]) {
			expect(formatDate(d, "en-US", style)).toBe(before[style]());
		}
		expect(formatDate(d, "en-US", "date")).toBe("12/1/2026");
		expect(formatDate(d, "en-US", "dateTimeFull")).toBe("12/1/2026, 3:04:05 PM");
	});

	test("takes ISO strings and unix milliseconds; bad input is empty", () => {
		expect(formatDate(d.toISOString(), "en-US", "date")).toBe("12/1/2026");
		expect(formatDate(d.getTime(), "en-US", "date")).toBe("12/1/2026");
		expect(formatDate("not a date", "en-US")).toBe("");
	});

	test("follows the locale", () => {
		expect(formatDate(d, "pt-BR", "date")).toBe("01/12/2026");
		expect(formatDate(d, "en-GB", "time")).toBe("15:04");
	});
});
