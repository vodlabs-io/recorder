import type { Tag } from "@shared/types"

// The daemon's rules for a Tag's name and color (vlconfig/tags.go), mirrored
// so the app can explain a refusal before sending anything. The daemon still
// decides.
export const MAX_TAG_NAME_LEN = 40

// TAG_COLORS are the colors a Tag can have besides gray, which is no color.
// None is red or amber: those mean recording and attention.
export const TAG_COLORS = ["blue", "cyan", "teal", "green", "indigo", "violet", "pink"] as const
export type TagColor = (typeof TAG_COLORS)[number]

const TAG_CHIP_CLASSES: Record<TagColor | "gray", string> = {
  gray: "bg-zinc-100 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300",
  blue: "bg-blue-100 text-blue-800 dark:bg-blue-950 dark:text-blue-300",
  cyan: "bg-cyan-100 text-cyan-800 dark:bg-cyan-950 dark:text-cyan-300",
  teal: "bg-teal-100 text-teal-800 dark:bg-teal-950 dark:text-teal-300",
  green: "bg-green-100 text-green-800 dark:bg-green-950 dark:text-green-300",
  indigo: "bg-indigo-100 text-indigo-800 dark:bg-indigo-950 dark:text-indigo-300",
  violet: "bg-violet-100 text-violet-800 dark:bg-violet-950 dark:text-violet-300",
  pink: "bg-pink-100 text-pink-800 dark:bg-pink-950 dark:text-pink-300",
}

// tagColorKey reads a Tag's color as one the app draws. A hand-edited color it
// doesn't know draws gray.
export function tagColorKey(color: string | undefined): TagColor | "gray" {
  return (TAG_COLORS as readonly string[]).includes(color ?? "") ? (color as TagColor) : "gray"
}

export function tagChipClasses(color: string | undefined): string {
  return TAG_CHIP_CLASSES[tagColorKey(color)]
}

export function tagColorLabel(color: TagColor | "gray"): string {
  return color.charAt(0).toUpperCase() + color.slice(1)
}

// foldName is a name as the daemon compares it: trimmed, inner whitespace
// collapsed, case ignored.
function foldName(name: string): string {
  return name.trim().replace(/\s+/g, " ").toLowerCase()
}

export function sameTagName(a: string, b: string): boolean {
  return foldName(a) === foldName(b)
}

export function findTag(tags: readonly Tag[], name: string): Tag | undefined {
  return tags.find((t) => sameTagName(t.name, name))
}

// checkTagName returns the name the daemon would store, or why it refuses it,
// in the daemon's own words.
export function checkTagName(raw: string): { name: string } | { error: string } {
  const name = raw.trim().replace(/\s+/g, " ")
  if (name === "") return { error: "A tag needs a name." }
  if ([...name].length > MAX_TAG_NAME_LEN) {
    return { error: `A tag name can be at most ${MAX_TAG_NAME_LEN} characters.` }
  }
  if (name.includes(",")) return { error: "A tag name can't contain a comma." }
  if (/[\u0000-\u001f\u007f-\u009f]/.test(name)) {
    return { error: "A tag name can't contain control characters." }
  }
  return { name }
}

export function compareTagNames(a: string, b: string): number {
  return a.localeCompare(b, undefined, { sensitivity: "base" })
}

// streamerTagKey is how a Streamer is looked up among Tag members, which the
// daemon stores lowercase.
export function streamerTagKey(platform: string, username: string): string {
  return `${platform.toLowerCase()}/${username.toLowerCase()}`
}

// TagIndex maps a Streamer to its Tags, sorted by name.
export type TagIndex = ReadonlyMap<string, readonly Tag[]>

const NO_TAGS: readonly Tag[] = []

export function indexTags(tags: readonly Tag[] | null): TagIndex {
  const index = new Map<string, Tag[]>()
  for (const t of tags ?? []) {
    for (const s of t.streamers) {
      const key = streamerTagKey(s.platform, s.username)
      const list = index.get(key)
      if (list) list.push(t)
      else index.set(key, [t])
    }
  }
  for (const list of index.values()) list.sort((a, b) => compareTagNames(a.name, b.name))
  return index
}

export function tagsOf(index: TagIndex, platform: string, username: string): readonly Tag[] {
  return index.get(streamerTagKey(platform, username)) ?? NO_TAGS
}

// TagFilter shows what carries any of the named Tags, plus, with untagged,
// what carries none.
export type TagFilter = { tags: string[]; untagged: boolean }

export const EMPTY_TAG_FILTER: TagFilter = { tags: [], untagged: false }

export function tagFilterActive(f: TagFilter): boolean {
  return f.untagged || f.tags.length > 0
}

export function matchesTagFilter(rowTags: readonly Tag[], f: TagFilter): boolean {
  if (!tagFilterActive(f)) return true
  if (f.untagged && rowTags.length === 0) return true
  return f.tags.some((name) => rowTags.some((t) => sameTagName(t.name, name)))
}

// matchesTagSearch is search over Tag names: q is the search box's text,
// trimmed and lowercased.
export function matchesTagSearch(rowTags: readonly Tag[], q: string): boolean {
  return q !== "" && rowTags.some((t) => t.name.toLowerCase().includes(q))
}

// effectiveTagFilter is a remembered filter as it applies now: names of Tags
// that no longer exist drop out, and the rest take the stored spelling.
export function effectiveTagFilter(f: TagFilter, tags: readonly Tag[]): TagFilter {
  const names: string[] = []
  for (const name of f.tags) {
    const t = findTag(tags, name)
    if (t && !names.includes(t.name)) names.push(t.name)
  }
  if (names.length === f.tags.length && names.every((n, i) => n === f.tags[i])) return f
  return { tags: names, untagged: f.untagged }
}

// renameInTagFilter follows a rename, or a merge into another Tag.
export function renameInTagFilter(f: TagFilter, from: string, to: string): TagFilter {
  if (!f.tags.some((n) => sameTagName(n, from))) return f
  const names: string[] = []
  for (const n of f.tags) {
    const next = sameTagName(n, from) ? to : n
    if (!names.some((m) => sameTagName(m, next))) names.push(next)
  }
  return { tags: names, untagged: f.untagged }
}

export function removeFromTagFilter(f: TagFilter, name: string): TagFilter {
  if (!f.tags.some((n) => sameTagName(n, name))) return f
  return { tags: f.tags.filter((n) => !sameTagName(n, name)), untagged: f.untagged }
}

// readTagFilter accepts a stored filter only in its own shape.
export function readTagFilter(raw: unknown): TagFilter {
  if (!raw || typeof raw !== "object") return EMPTY_TAG_FILTER
  const r = raw as Partial<TagFilter>
  const tags = Array.isArray(r.tags) ? r.tags.filter((n): n is string => typeof n === "string") : []
  return { tags, untagged: r.untagged === true }
}
