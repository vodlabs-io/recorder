import { describe, expect, test } from "bun:test";
import { describeClockSkew } from "./clock-skew";

describe("describeClockSkew", () => {
  test.each([
    [1, "1 second"],
    [54, "54 seconds"],
    [190, "3 minutes"],
    [59 * 60 + 40, "1 hour"],
    [10 * 3600 + 21 * 60 + 54, "10 hours 22 minutes"],
    [-(10 * 3600 + 21 * 60 + 54), "10 hours 22 minutes"],
    [2 * 3600, "2 hours"],
    [26 * 3600 + 10 * 60, "1 day 2 hours"],
    [72 * 3600, "3 days"],
  ])("%p seconds reads %p", (sec, want) => {
    expect(describeClockSkew(sec)).toBe(want);
  });
});
