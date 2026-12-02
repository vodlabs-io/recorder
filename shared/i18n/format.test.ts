import { describe, expect, test } from "bun:test";
import { formatDuration } from "./format";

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

	// Korean and Chinese, whose narrow units read the same in every ICU build
	// tested; Japanese and Spanish ones vary between ICU versions.
	test("units follow the locale", () => {
		expect(formatDuration(3 * 86400 + 4 * 3600, "ko")).toBe("3일 4시간");
		expect(formatDuration(5 * 60, "ko")).toBe("5분");
		expect(formatDuration(2 * 3600, "zh-Hans")).toBe("2小时0分钟");
	});
});
