import { describe, expect, test } from "bun:test"
import { looksLikeProxyLink, parseProxyLink } from "./proxy-link"

// The same cases as appproxy's TestParseLink, so a link the app splits is one
// the daemon accepts.

describe("parseProxyLink", () => {
  const good: [string, ReturnType<typeof parseProxyLink>][] = [
    ["socks5://alice:pa%3Ass@proxy.example:1080", { host: "proxy.example", port: 1080, username: "alice", password: "pa:ss" }],
    ["socks5h://proxy.example:1080/", { host: "proxy.example", port: 1080, username: "", password: "" }],
    ["SOCKS://u@[2001:db8::1]:9050", { host: "2001:db8::1", port: 9050, username: "u", password: "" }],
    ["alice:secret@proxy.example:1080", { host: "proxy.example", port: 1080, username: "alice", password: "secret" }],
    ["proxy.example:1080", { host: "proxy.example", port: 1080, username: "", password: "" }],
    ["proxy.example:1080:alice:secret", { host: "proxy.example", port: 1080, username: "alice", password: "secret" }],
    ["  socks5://bücher.example:1080 ", { host: "bücher.example", port: 1080, username: "", password: "" }],
  ]
  for (const [link, want] of good) {
    test(link, () => expect(parseProxyLink(link)).toEqual(want))
  }

  for (const bad of [
    "http://proxy.example:8080",
    "proxy.example",
    "socks5://proxy.example:1080/path",
    "proxy.example:port:alice:secret",
    "",
  ]) {
    test(`refuses ${JSON.stringify(bad)}`, () => expect(() => parseProxyLink(bad)).toThrow())
  }
})

test("looksLikeProxyLink", () => {
  for (const t of ["socks5://h:1", "a@h:1", "h:1080", "h:1080:a:b"]) expect(looksLikeProxyLink(t)).toBe(true)
  for (const t of ["proxy.example", "2001:db8::1", "[2001:db8::1]", ""]) expect(looksLikeProxyLink(t)).toBe(false)
})
