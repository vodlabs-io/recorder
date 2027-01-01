import {
  readTagFilter,
  removeFromTagFilter,
  renameInTagFilter,
  type TagFilter,
} from "@/lib/tags"

// The preferences that hold a remembered Tag filter, one per screen.
export type TagFilterPref = "dashboard_tag_filter" | "archive_tag_filter"
const TAG_FILTER_PREFS: TagFilterPref[] = ["dashboard_tag_filter", "archive_tag_filter"]

// TagsSlice holds the Manage tags dialog, which any Tag control can open, and
// keeps remembered Tag filters in step with renames and deletes made here.
export interface TagsSlice {
  manageTagsOpen: boolean
  setManageTagsOpen: (open: boolean) => void
  // followTagRename moves remembered filters from one name to another: a
  // rename, or a merge into another Tag.
  followTagRename: (from: string, to: string) => void
  followTagDelete: (name: string) => void
}

export const createTagsSlice = (set: any, get: any): TagsSlice => {
  const update = (change: (f: TagFilter) => TagFilter) => {
    const prefs = get().prefs
    const next: Partial<Record<TagFilterPref, TagFilter>> = {}
    for (const key of TAG_FILTER_PREFS) {
      const was = readTagFilter(prefs[key])
      const now = change(was)
      if (now !== was) next[key] = now
    }
    if (Object.keys(next).length > 0) void get().persistPrefs(next)
  }
  return {
    manageTagsOpen: false,
    setManageTagsOpen: (open) => set({ manageTagsOpen: open }),
    followTagRename: (from, to) => update((f) => renameInTagFilter(f, from, to)),
    followTagDelete: (name) => update((f) => removeFromTagFilter(f, name)),
  }
}
