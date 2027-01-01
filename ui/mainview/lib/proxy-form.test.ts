import { describe, expect, test } from "bun:test"
import type { ProxyState } from "@/lib/daemon"
import { formEdited, formFrom, nextForm } from "./proxy-form"

const off: ProxyState = {
  enabled: false,
  host: "",
  port: 0,
  has_password: false,
  available: true,
  status: { enabled: false, state: "off" },
}
const on: ProxyState = {
  ...off,
  enabled: true,
  host: "127.0.0.1",
  port: 1081,
  username: "e2e",
  has_password: true,
}

describe("formEdited", () => {
  test("a form just read is not edited", () => {
    expect(formEdited(formFrom(on), on)).toBe(false)
    expect(formEdited({ ...formFrom(on), host: " 127.0.0.1 " }, on)).toBe(false)
  })
  test("a changed field or a typed password is", () => {
    expect(formEdited({ ...formFrom(on), host: "proxy.example" }, on)).toBe(true)
    expect(formEdited({ ...formFrom(on), port: "1080" }, on)).toBe(true)
    expect(formEdited({ ...formFrom(on), username: "" }, on)).toBe(true)
    expect(formEdited({ ...formFrom(on), password: "x", passwordTouched: true }, on)).toBe(true)
  })
})

describe("nextForm", () => {
  test("the first read fills the form", () => {
    expect(nextForm(null, null, on)).toEqual(formFrom(on))
  })
  // The setting changed elsewhere, such as with `vod proxy`, while the page was open.
  test("an untouched form follows the new setting", () => {
    expect(nextForm(formFrom(off), off, on)).toEqual(formFrom(on))
  })
  test("edits not yet saved are kept", () => {
    const typing = { ...formFrom(off), host: "proxy.example", port: "1080" }
    expect(nextForm(typing, off, on)).toBe(typing)
  })
})
