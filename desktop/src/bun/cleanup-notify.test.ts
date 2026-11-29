import { describe, expect, test } from "bun:test";
import { CleanupNotifier } from "./cleanup-notify";
import type { RetentionStatus } from "../../../shared/types";

function status(over: Partial<RetentionStatus>): RetentionStatus {
  return {
    policy: { enabled: true, max_age: "30d", max_storage: "", min_free_space: "", keep_favorites: true, notify: true },
    attention: [],
    ...over,
  } as RetentionStatus;
}

const run = (id: number, deleted: number) =>
  ({ id, deleted, freed_bytes: deleted * 2 ** 30, state: "done" }) as RetentionStatus["last_run"];

describe("CleanupNotifier", () => {
  test("announces new runs that deleted something, not the one it started with", () => {
    const seen: string[] = [];
    const n = new CleanupNotifier((t) => seen.push(t));
    n.update(status({ last_run: run(1, 3) }));
    n.update(status({ last_run: run(1, 3) }));
    n.update(status({ last_run: run(2, 0) }));
    n.update(status({ last_run: run(3, 2) }));
    expect(seen).toEqual(["Cleanup freed 2.0 GB"]);
  });

  test("respects the notify setting", () => {
    const seen: string[] = [];
    const n = new CleanupNotifier((t) => seen.push(t));
    n.update(status({}));
    const off = status({ last_run: run(5, 1) });
    off.policy.notify = false;
    n.update(off);
    expect(seen).toEqual([]);
  });

  test("announces a pause once", () => {
    const seen: string[] = [];
    const n = new CleanupNotifier((t) => seen.push(t));
    n.update(status({}));
    const p = status({ paused: { kind: "safety_stop", since: "t1", message: "stopped" } });
    n.update(p);
    n.update(p);
    expect(seen).toEqual(["Cleanup paused"]);
  });
});
