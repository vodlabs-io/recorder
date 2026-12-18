import { useCallback, useMemo } from "react"
import {
  EMPTY_TAG_FILTER,
  effectiveTagFilter,
  indexTags,
  readTagFilter,
  type TagFilter,
  type TagIndex,
} from "@/lib/tags"
import type { Tag } from "@/lib/daemon"
import { appStore } from "./app-state"
import type { TagFilterPref } from "./tags"

const NO_TAGS: Tag[] = []

// useTags returns every Tag, and whether the daemon has Tags at all: one that
// doesn't gets no Tag controls.
export function useTags(): { tags: Tag[]; supported: boolean } {
  const tags = appStore((s) => s.tags)
  return { tags: tags ?? NO_TAGS, supported: tags !== null }
}

export function useTagIndex(): TagIndex {
  const tags = appStore((s) => s.tags)
  return useMemo(() => indexTags(tags), [tags])
}

// useTagFilterPref is a screen's remembered Tag filter, as it applies to the
// Tags there are now, and a setter that remembers a new one.
export function useTagFilterPref(key: TagFilterPref): [TagFilter, (f: TagFilter) => void] {
  const raw = appStore((s) => s.prefs[key])
  const tags = appStore((s) => s.tags)
  const filter = useMemo(
    () => (tags === null ? EMPTY_TAG_FILTER : effectiveTagFilter(readTagFilter(raw), tags)),
    [raw, tags],
  )
  const setFilter = useCallback(
    (f: TagFilter) => void appStore.getState().persistPrefs({ [key]: f }),
    [key],
  )
  return [filter, setFilter]
}
