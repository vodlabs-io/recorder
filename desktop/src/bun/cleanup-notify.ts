import type { RetentionStatus } from "../../../shared/types";
import { formatBytes } from "../../../shared/i18n/format";
import { i18n, locale } from "./i18n";

const t = i18n.getFixedT(null, "desktop", "notify");

// MARK: Cleanup notifications
//
// A native notification when automatic cleanup deletes recordings or pauses,
// so a recording never disappears unannounced while the window is closed to
// the tray. Fired from the daemon.retention KV doc: one per finished run, one
// per pause. The first doc seen after connecting only sets the baseline, so a
// restart doesn't re-announce an old run.

export type Notify = (title: string, body: string) => void;

export class CleanupNotifier {
  private lastRun: number | null = null;
  private pausedSince: string | null = null;
  private primed = false;

  constructor(private readonly notify: Notify) {}

  update(status: RetentionStatus | null): void {
    if (!status) return;
    const run = status.last_run;
    const paused = status.paused?.since ?? null;
    if (!this.primed) {
      this.primed = true;
      this.lastRun = run?.id ?? null;
      this.pausedSince = paused;
      return;
    }
    if (run && run.id !== this.lastRun) {
      this.lastRun = run.id;
      if (status.policy.notify && run.deleted > 0 && run.state !== "paused") {
        this.notify(
          t("cleanupFreed", { size: formatBytes(run.freed_bytes, locale()) }),
          t("cleanupDeleted", { count: run.deleted }),
        );
      }
    }
    if (paused && paused !== this.pausedSince) {
      this.notify(t("cleanupPaused"), status.paused!.message);
    }
    this.pausedSince = paused;
  }
}
