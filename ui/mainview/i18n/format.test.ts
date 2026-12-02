import { describe, expect, test } from "bun:test"
import { formatAge } from "./format"

describe("formatAge", () => {
  test("English keeps one narrow unit", () => {
    const day = 86400
    expect(formatAge(400 * day)).toBe("1y")
    expect(formatAge(65 * day)).toBe("2mo")
    expect(formatAge(13 * day)).toBe("1w")
    expect(formatAge(4 * day)).toBe("4d")
    expect(formatAge(5 * 3600 + 59)).toBe("5h")
    expect(formatAge(3 * 60 + 1)).toBe("3m")
    expect(formatAge(10)).toBe("10s")
  })
})
