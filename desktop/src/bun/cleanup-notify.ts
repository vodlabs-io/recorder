import type { RetentionStatus } from "../../../shared/types";

// MARK: Cleanup notifications
//
// A native notification when automatic cleanup deletes recordings or pauses,
// so a recording never disappears unannounced while the window is closed to
// the tray. Fired from the daemon.retention KV doc: one per finished run, one
// per pause. The first doc seen after connecting only sets the baseline, so a
// restart doesn't re-announce an old run.

export type Notify = (title: string, body: string) => void;

function formatBytes(bytes: number): string {
  if (!bytes || bytes < 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${units[i]}`;
}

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
        const n = run.deleted;
        this.notify(
          `Cleanup freed ${formatBytes(run.freed_bytes)}`,
          `Deleted ${n} recording${n === 1 ? "" : "s"}. The VOD Archive's history says which and why.`,
        );
      }
    }
    if (paused && paused !== this.pausedSince) {
      this.notify("Cleanup paused", status.paused!.message);
    }
    this.pausedSince = paused;
  }
}
