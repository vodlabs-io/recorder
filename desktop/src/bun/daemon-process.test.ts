import { afterEach, beforeEach, describe, expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "fs";
import { tmpdir } from "os";
import { join } from "path";
import { discardCachedDaemon, killedAtLaunch } from "./daemon-process";

// A downloaded daemon macOS won't run is SIGKILLed before it starts (#140).
// The app throws such a download away so its next start can fall back, and
// these pin down which deaths count and which binaries it may delete.

describe("killedAtLaunch", () => {
  test("is a SIGKILL on macOS", () => {
    expect(killedAtLaunch({ signalCode: "SIGKILL" }, "darwin")).toBe(true);
  });

  test("is not a daemon that is still running or exited by itself", () => {
    expect(killedAtLaunch({ signalCode: null }, "darwin")).toBe(false);
    expect(killedAtLaunch({ signalCode: "SIGTERM" }, "darwin")).toBe(false);
  });

  test("is not a SIGKILL elsewhere, where it doesn't mean a refused binary", () => {
    expect(killedAtLaunch({ signalCode: "SIGKILL" }, "linux")).toBe(false);
    expect(killedAtLaunch({ signalCode: "SIGKILL" }, "win32")).toBe(false);
  });
});

describe("discardCachedDaemon", () => {
  let dir: string;
  let cacheRoot: string;

  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), "daemon-cache-"));
    cacheRoot = join(dir, "cache", "vodlabs", "recorder", "daemon");
  });

  afterEach(() => {
    rmSync(dir, { recursive: true, force: true });
  });

  function file(path: string): string {
    mkdirSync(join(path, ".."), { recursive: true });
    writeFileSync(path, "binary");
    return path;
  }

  test("deletes a binary in the download cache", () => {
    const exe = file(join(cacheRoot, "0.0.31", "darwin_arm64", "vlrecd"));
    const older = file(join(cacheRoot, "0.0.30", "darwin_arm64", "vlrecd"));
    expect(discardCachedDaemon(exe, cacheRoot)).toBe(true);
    expect(existsSync(exe)).toBe(false);
    expect(existsSync(older)).toBe(true);
  });

  test("leaves a binary outside the cache alone", () => {
    const onPath = file(join(dir, "bin", "vlrecd"));
    expect(discardCachedDaemon(onPath, cacheRoot)).toBe(false);
    expect(existsSync(onPath)).toBe(true);

    const beside = file(join(dir, "cache", "vodlabs", "recorder", "daemon-old", "vlrecd"));
    expect(discardCachedDaemon(beside, cacheRoot)).toBe(false);
    expect(existsSync(beside)).toBe(true);
  });

  test("never deletes the cache itself", () => {
    mkdirSync(cacheRoot, { recursive: true });
    expect(discardCachedDaemon(cacheRoot, cacheRoot)).toBe(false);
    expect(existsSync(cacheRoot)).toBe(true);
  });

  test("reports nothing deleted when the binary is already gone", () => {
    const exe = join(cacheRoot, "0.0.31", "darwin_arm64", "vlrecd");
    expect(discardCachedDaemon(exe, cacheRoot)).toBe(false);
  });
});
