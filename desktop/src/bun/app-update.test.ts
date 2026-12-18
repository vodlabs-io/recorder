import { describe, expect, test } from "bun:test";
import { AppUpdater, PROXY_UPDATE_MESSAGE, type AppUpdaterBackend } from "./app-update";

// Electrobun's downloadUpdate() and applyUpdate() resolve whether or not the
// native updater succeeded, and the outcome is only in updateInfo(). These tests
// script that behaviour and check that a failure never reads as "ready" and that
// its reason reaches the Update tab.

type Info = ReturnType<AppUpdaterBackend["updateInfo"]>;
type Entry = Parameters<Parameters<AppUpdaterBackend["onStatusChange"]>[0] & {}>[0];

type Script = {
  // updateInfo() after downloadUpdate() and applyUpdate() resolve.
  afterDownload?: Partial<Info>;
  afterApply?: Partial<Info>;
  // Status entries delivered as soon as a listener is registered, as Electrobun
  // replays the startup reconciliation.
  pending?: Entry[];
};

function makeBackend(script: Script = {}) {
  let info: Info = { version: "", hash: "", updateAvailable: false, updateReady: false, error: "" };
  let listener: ((entry: Entry) => void) | null = null;
  const calls: string[] = [];
  const backend = {
    getLocalInfo: async () => ({
      version: "0.0.34",
      hash: "old",
      channel: "stable",
      baseUrl: "https://example.invalid",
      name: "VodLabsRecorder",
      identifier: "com.vodlabs.recorder",
    }),
    onStatusChange: (l: ((entry: Entry) => void) | null) => {
      listener = l;
      for (const entry of script.pending ?? []) l?.(entry);
    },
    checkForUpdate: async () => {
      calls.push("check");
      info = { version: "0.0.40", hash: "new", updateAvailable: true, updateReady: false, error: "" };
      return info;
    },
    downloadUpdate: async () => {
      calls.push("download");
      info = { ...info, updateReady: true, error: "", ...script.afterDownload };
    },
    applyUpdate: async () => {
      calls.push("apply");
      info = { ...info, error: "", ...script.afterApply };
    },
    updateInfo: () => info,
  } as unknown as AppUpdaterBackend;
  return { backend, calls, emit: (entry: Entry) => listener?.(entry) };
}

function makeUpdater(backend: AppUpdaterBackend, proxy = { on: false }) {
  const notified: string[] = [];
  const updater = new AppUpdater({
    updater: backend,
    readOnly: false,
    notify: async (_kind, version) => {
      notified.push(version);
    },
    proxyOn: () => proxy.on,
  });
  return { updater, notified };
}

// prime runs start()'s wiring without its timers.
async function prime(updater: AppUpdater, backend: AppUpdaterBackend): Promise<void> {
  const local = await backend.getLocalInfo();
  const u = updater as unknown as {
    set(patch: object): void;
    watchStatus(): void;
  };
  u.set({ currentVersion: local.version, channel: local.channel });
  u.watchStatus();
}

describe("AppUpdater", () => {
  test("a finished download is ready to install", async () => {
    const { backend } = makeBackend();
    const { updater, notified } = makeUpdater(backend);
    await prime(updater, backend);

    const status = await updater.check();

    expect(status.phase).toBe("ready");
    expect(status.availableVersion).toBe("0.0.40");
    expect(status.message).toBeNull();
    expect(notified).toEqual(["0.0.40"]);
  });

  test("a download that failed natively is an error, not ready", async () => {
    const { backend } = makeBackend({
      afterDownload: { updateReady: false, error: "Failed to download update: UpdateHttpStatus" },
    });
    const { updater, notified } = makeUpdater(backend);
    await prime(updater, backend);

    const status = await updater.check();

    expect(status.phase).toBe("error");
    expect(status.message).toBe("Failed to download update: UpdateHttpStatus");
    expect(updater.isReady()).toBe(false);
    expect(notified).toEqual([]);
  });

  test("a failed install throws its reason and prepares the update again", async () => {
    const { backend, calls } = makeBackend({
      afterApply: { error: "Cannot apply update: UpdateTaskCommandFailed" },
    });
    const { updater } = makeUpdater(backend);
    await prime(updater, backend);
    await updater.check();

    await expect(updater.apply()).rejects.toThrow("Cannot apply update: UpdateTaskCommandFailed");

    // The re-check runs in the background; let it settle.
    const status = await updater.check();
    expect(status.phase).toBe("ready");
    expect(calls).toEqual(["check", "download", "apply", "check", "download"]);
  });

  test("an install that hands off resolves without an error", async () => {
    const { backend } = makeBackend();
    const { updater } = makeUpdater(backend);
    await prime(updater, backend);
    await updater.check();

    await expect(updater.apply()).resolves.toBeUndefined();
  });

  test("the last launch's failed install is shown until the next attempt", async () => {
    const failure = "Update to 0.0.40 failed during replace: AccessDenied";
    const { backend } = makeBackend({
      pending: [
        {
          status: "error",
          message: failure,
          timestamp: 1,
          details: { currentHash: "old", latestHash: "new", errorMessage: "AccessDenied" },
        },
      ],
      afterApply: { error: "Cannot apply update: UpdateTaskCommandFailed" },
    });
    const { updater } = makeUpdater(backend);
    await prime(updater, backend);

    expect(updater.getStatus().phase).toBe("error");
    expect(updater.getStatus().message).toBe(failure);

    let status = await updater.check();
    expect(status.phase).toBe("ready");
    expect(status.message).toBe(failure);

    // The new attempt's own error replaces it (the install sequence shows it).
    await expect(updater.apply()).rejects.toThrow("UpdateTaskCommandFailed");
    status = await updater.check();
    expect(status.phase).toBe("ready");
    expect(status.message).toBeNull();
  });

  test("a failure for the version already running is not shown", async () => {
    const { backend } = makeBackend({
      pending: [
        {
          status: "error",
          message: "Update to 0.0.34 failed during replace: AccessDenied",
          timestamp: 1,
          details: { currentHash: "old", latestHash: "old" },
        },
      ],
    });
    const { updater } = makeUpdater(backend);
    await prime(updater, backend);

    expect(updater.getStatus().phase).toBe("idle");
    expect(updater.getStatus().message).toBeNull();
  });

  test("an error during a check is left to the check", async () => {
    const { backend, emit } = makeBackend();
    const { updater } = makeUpdater(backend);
    await prime(updater, backend);

    const pending = updater.check();
    emit({ status: "error", message: "Failed to download update: x", timestamp: 1 });
    const status = await pending;

    expect(status.phase).toBe("ready");
    expect(status.message).toBeNull();
  });
  test("pauses checks, downloads and installs while the proxy is on", async () => {
    const { backend, calls } = makeBackend();
    const proxy = { on: true };
    const { updater, notified } = makeUpdater(backend, proxy);
    await prime(updater, backend);

    const status = await updater.check();
    expect(status.phase).toBe("disabled");
    expect(status.message).toBe(PROXY_UPDATE_MESSAGE);
    expect(calls).toEqual([]);
    await expect(updater.apply()).rejects.toThrow(PROXY_UPDATE_MESSAGE);
    expect(calls).toEqual([]);

    proxy.on = false;
    const after = await updater.check();
    expect(after.phase).toBe("ready");
    expect(after.message).toBeNull();
    expect(calls).toEqual(["check", "download"]);
    expect(notified).toEqual(["0.0.40"]);
  });

  test("a build downloaded before the proxy came on waits until it goes off", async () => {
    const { backend, calls } = makeBackend();
    const proxy = { on: false };
    const { updater } = makeUpdater(backend, proxy);
    await prime(updater, backend);
    await updater.check();
    expect(updater.isReady()).toBe(true);

    proxy.on = true;
    await updater.check();
    expect(updater.isReady()).toBe(false);
    await expect(updater.apply()).rejects.toThrow(PROXY_UPDATE_MESSAGE);
    expect(calls).toEqual(["check", "download"]);
  });
});
