import { Updater } from "electrobun/main";
import type { AppUpdateStatus } from "../../../shared/types";
import { devBuildInfo, devBuildMessage } from "./dev-build";
import { installFolderWritable, READ_ONLY_INSTALL_MESSAGE } from "./install-folder";
import { proxyOn } from "./proxy-gate";
import { notifyOnce } from "./update-notify";

// MARK: App self-update
// ---------------------------------------------------------------------------
// AppUpdater wraps Electrobun's Updater (hash-based BSDIFF self-update) for the
// desktop app — one half of the Update tab; DaemonUpdater owns the other. It
// checks on a light background loop, auto-downloads a found build so installing
// is one click, and fires a debounced native notification once the build is
// ready to install.
//
// Electrobun's downloadUpdate() and applyUpdate() resolve even when the native
// updater failed; updateInfo() says how they ended, so every call is followed
// by a read of it. Updater status goes to the desktop log, and download and
// install failures are reported as errors.
//
// All of this must live in the bun process: Electrobun's Updater only exists in
// electrobun/bun, and the bun process outlives the webview (which is destroyed
// when the window closes to the tray, so it can't be the one to notify).
// ---------------------------------------------------------------------------

// Shown while the proxy is on: the updater can't use it, and would connect
// directly.
export const PROXY_UPDATE_MESSAGE =
  "App updates are paused while Recorder's proxy is on, because they can't go through it yet. " +
  "Download new versions from vodlabs.io, or turn the proxy off to update here.";

// Background cadence. STARTUP_DELAY_MS gives launch a moment before the first
// check; CHECK_INTERVAL_MS is the steady-state re-check. The Update tab also
// calls check() on mount, so opening it never shows a stale answer.
const STARTUP_DELAY_MS = 10_000;
const CHECK_INTERVAL_MS = 6 * 60 * 60 * 1000; // 6h

// The part of Electrobun's Updater this module uses, so tests can script it.
export type AppUpdaterBackend = Pick<
  typeof Updater,
  | "getLocalInfo"
  | "onStatusChange"
  | "checkForUpdate"
  | "downloadUpdate"
  | "applyUpdate"
  | "updateInfo"
>;

export type AppUpdaterDeps = {
  updater: AppUpdaterBackend;
  // Whether the install folder can't be written, which turns self-update off.
  readOnly: boolean;
  notify: typeof notifyOnce;
  // Whether Recorder's proxy is on, which pauses checks and downloads.
  proxyOn: () => boolean;
};

function emptyStatus(): AppUpdateStatus {
  return {
    phase: "idle",
    currentVersion: "",
    channel: "",
    availableVersion: null,
    progress: null,
    message: null,
    build: null,
  };
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export class AppUpdater {
  private status: AppUpdateStatus = emptyStatus();
  // Pushed on every status change (set by index.ts, which folds both halves
  // into one UpdateState for the webview).
  private onChange: () => void = () => {};
  // Coalesces an overlapping manual check and periodic tick into one run.
  private checking: Promise<AppUpdateStatus> | null = null;
  // True while apply() waits on Electrobun, so an error it emits is not taken
  // for the result of an earlier install.
  private applying = false;
  // How the previous install attempt failed, as Electrobun reports it on the
  // next launch. Shown under the update until the next install attempt.
  private lastInstallFailure: string | null = null;
  private readonly updater: AppUpdaterBackend;
  // In a read-only install folder, checks still report a newer version, but
  // nothing is downloaded or installed.
  private readonly readOnly: boolean;
  private readonly notify: typeof notifyOnce;
  private readonly proxyOn: () => boolean;

  constructor(deps: Partial<AppUpdaterDeps> = {}) {
    this.updater = deps.updater ?? Updater;
    this.readOnly = deps.readOnly ?? !installFolderWritable(process.execPath);
    this.notify = deps.notify ?? notifyOnce;
    this.proxyOn = deps.proxyOn ?? proxyOn;
  }

  setOnChange(cb: () => void): void {
    this.onChange = cb;
  }

  getStatus(): AppUpdateStatus {
    return this.status;
  }

  // isReady reports whether a downloaded build is waiting to be installed, so
  // the install sequence knows whether to call apply() at all — applyUpdate() is
  // a silent no-op when nothing was downloaded.
  isReady(): boolean {
    return this.status.phase === "ready";
  }

  private set(patch: Partial<AppUpdateStatus>): void {
    this.status = { ...this.status, ...patch };
    try {
      this.onChange();
    } catch {
      /* transport not ready; the webview pulls state on mount */
    }
  }

  // setDevBuild reads the checkout again on every check, so the Update tab
  // follows commits made while the app runs.
  private setDevBuild(): void {
    const build = devBuildInfo();
    this.set({ phase: "disabled", build, message: devBuildMessage(build) });
  }

  // start primes the local version/channel, follows Electrobun's status stream,
  // and — unless this is a dev build (updates disabled) — schedules the first
  // check and the periodic loop.
  async start(): Promise<void> {
    let local: { version: string; channel: string };
    try {
      local = await this.updater.getLocalInfo();
    } catch (err) {
      console.warn(`[app-update] updater unavailable: ${errorText(err)}`);
      local = { version: "", channel: "" };
    }
    this.set({ currentVersion: local.version, channel: local.channel });
    this.watchStatus();

    if (local.channel === "dev") {
      this.setDevBuild();
      return;
    }

    setTimeout(() => void this.check(), STARTUP_DELAY_MS);
    setInterval(() => void this.check(), CHECK_INTERVAL_MS);
  }

  // watchStatus logs Electrobun's status stream and lifts download progress out
  // of it. The imperative check()/download()/apply() flow owns the major phases
  // and logs its own failures. An error that arrives while none of those runs is
  // the result of the last install, which Electrobun reconciles at startup.
  private watchStatus(): void {
    this.updater.onStatusChange((entry) => {
      if (entry.status === "download-progress") {
        if (entry.details?.progress != null) {
          this.set({
            phase: "downloading",
            progress: Math.round(entry.details.progress),
          });
        }
        return;
      }
      if (entry.status !== "error") {
        console.log(`[app-update] ${entry.status}: ${entry.message}`);
        return;
      }
      if (this.checking || this.applying) return;
      // An attempt at the version already running has nothing left to retry.
      const details = entry.details;
      if (details?.latestHash && details.latestHash === details.currentHash) {
        console.warn(`[app-update] ${entry.message}`);
        return;
      }
      console.error(`[app-update] last install failed: ${entry.message}`);
      this.lastInstallFailure = entry.message;
      this.set({ phase: "error", message: entry.message, progress: null });
    });
  }

  // check runs one desktop-update check, auto-downloading when a newer build is
  // found and firing a debounced notification. Concurrent callers share one run.
  check(): Promise<AppUpdateStatus> {
    if (this.checking) return this.checking;
    this.checking = this.runCheck().finally(() => {
      this.checking = null;
    });
    return this.checking;
  }

  private async runCheck(): Promise<AppUpdateStatus> {
    if (this.status.channel === "dev") {
      this.setDevBuild();
      return this.status;
    }
    if (this.proxyOn()) {
      this.set({ phase: "disabled", message: PROXY_UPDATE_MESSAGE, progress: null });
      return this.status;
    }
    if (this.status.message === PROXY_UPDATE_MESSAGE) {
      this.set({ phase: "idle", message: null });
    }
    // Already downloaded and waiting to install: nothing left to learn, and the
    // Update tab re-checks on every mount, which must not replay the download.
    if (this.status.phase === "ready") return this.status;
    // Only advertise "checking" when there's no settled answer worth keeping on
    // screen. A background re-check shouldn't make a steady "Up to date" flicker.
    if (this.status.phase === "idle" || this.status.phase === "error") {
      this.set({ phase: "checking", message: null });
    }
    let res: Awaited<ReturnType<AppUpdaterBackend["checkForUpdate"]>>;
    try {
      res = await this.updater.checkForUpdate();
      if (res.error) throw new Error(res.error);
    } catch (err) {
      const message = errorText(err);
      console.warn(`[app-update] update check failed: ${message}`);
      this.set({ phase: "error", message, progress: null });
      return this.status;
    }
    if (this.readOnly) {
      this.set({
        phase: "disabled",
        availableVersion: res.updateAvailable ? res.version : null,
        message: READ_ONLY_INSTALL_MESSAGE,
        progress: null,
      });
      return this.status;
    }
    if (!res.updateAvailable) {
      this.set({ phase: "up-to-date", availableVersion: null, progress: null });
      return this.status;
    }
    // A newer build exists. Download it now so installing later is one click.
    this.set({
      phase: "downloading",
      availableVersion: res.version,
      progress: null,
    });
    try {
      await this.updater.downloadUpdate();
      const info = this.updater.updateInfo();
      if (!info.updateReady) {
        throw new Error(info.error || "The update didn't download.");
      }
    } catch (err) {
      const message = errorText(err);
      console.error(`[app-update] download of ${res.version} failed: ${message}`);
      this.set({ phase: "error", message, progress: null });
      return this.status;
    }
    this.set({ phase: "ready", progress: null, message: this.lastInstallFailure });
    void this.notify("app", res.version, {
      title: "Update ready to install",
      body: `VodLabs Recorder ${res.version} is ready. Open the app → Update to install it.`,
    });
    return this.status;
  }

  // apply installs the downloaded build and relaunches the app. Only meaningful
  // when isReady() — Electrobun's applyUpdate() silently does nothing otherwise.
  // The process exits mid-call once the installer has taken over. A failure
  // throws, and the build is prepared again so Install can be retried.
  async apply(): Promise<void> {
    if (this.proxyOn()) throw new Error(PROXY_UPDATE_MESSAGE);
    this.lastInstallFailure = null;
    this.applying = true;
    try {
      await this.updater.applyUpdate();
    } finally {
      this.applying = false;
    }
    const { error } = this.updater.updateInfo();
    if (!error) return;
    console.error(`[app-update] install failed: ${error}`);
    this.set({ phase: "error", message: null, progress: null });
    void this.check();
    throw new Error(error);
  }
}
