import { describe, expect, test } from "bun:test"
import type { DaemonMeta, ProxyStatus } from "@/lib/daemon"
import { daemonMetaEqual } from "./daemon"

const meta = (proxy: ProxyStatus | null): DaemonMeta => ({
  version: "1.0.0",
  recommendedVersion: null,
  updateRequired: false,
  blocked: false,
  blockedUntil: null,
  service: null,
  startTime: 1,
  subscriptionCount: 0,
  workerCount: 0,
  serverVersion: null,
  serverStartedAt: null,
  diskStatus: null,
  registration: null,
  retention: null,
  cloudLinkStatus: null,
  proxy,
})

const on: ProxyStatus = {
  enabled: true,
  server: "127.0.0.1:1081",
  auth: true,
  state: "ok",
  checked_at: 100,
  relay: "127.0.0.1:49614",
}

describe("daemonMetaEqual", () => {
  test("equal proxy statuses", () => {
    expect(daemonMetaEqual(meta(on), meta({ ...on }))).toBe(true)
    expect(daemonMetaEqual(meta(null), meta(null))).toBe(true)
  })

  // The proxy turned on or off outside the app, or its test result changed:
  // Settings › Network, the banner and the sidebar must see it.
  const changes: [string, ProxyStatus | null][] = [
    ["written for the first time", null],
    ["turned off", { enabled: false, state: "off", relay: on.relay }],
    ["failing", { ...on, state: "failing", step: "credentials", error: "the proxy asks for a username and password" }],
    ["checking", { ...on, state: "checking" }],
    ["tested again", { ...on, checked_at: 200 }],
    ["another server", { ...on, server: "127.0.0.1:1082" }],
    ["relay moved", { ...on, relay: "127.0.0.1:50000" }],
    ["relay stopped", { ...on, relay: undefined, relay_error: "address in use" }],
    ["WebRTC refused", { ...on, webrtc_refused_at: 300 }],
    ["setting saved", { ...on, setting_rev: 4 }],
  ]
  for (const [name, prev] of changes) {
    test(name, () => expect(daemonMetaEqual(meta(prev), meta(on))).toBe(false))
  }
})
