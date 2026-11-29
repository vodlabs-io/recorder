import { describe, expect, test } from "bun:test";
import { fetchRecordings } from "./recordings";
import type { VOD, VODListPage } from "../types";

const vod = (i: number) => ({ dir: `/r/${i}` }) as VOD;

// Three pages of two sessions each.
function pages(rev = "1") {
  const all = Array.from({ length: 6 }, (_, i) => vod(i));
  return async (offset: number): Promise<VODListPage> =>
    ({
      sessions: all.slice(offset, offset + 2),
      total: all.length,
      offset,
      unavailable_roots: [],
      scanned_at: "",
      rev,
      scanning: false,
    }) as VODListPage;
}

describe("fetchRecordings", () => {
  test("every snapshot is its own array, so memoized callers see each page", async () => {
    const seen: VOD[][] = [];
    const res = await fetchRecordings(pages(), { onPage: (p) => seen.push(p.sessions) });
    expect(seen.map((s) => s.length)).toEqual([2, 4, 6]);
    expect(new Set(seen).size).toBe(3);
    expect(res.sessions.length).toBe(6);
    expect(seen[0].length).toBe(2); // not grown by later pages
  });
});
