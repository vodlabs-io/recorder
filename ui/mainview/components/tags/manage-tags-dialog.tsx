import * as React from "react"
import { Pencil, Plus, Trash2 } from "lucide-react"
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { getDaemonClient, type Tag } from "@/lib/daemon"
import {
  TAG_COLORS,
  checkTagName,
  findTag,
  sameTagName,
  tagColorKey,
  tagColorLabel,
  type TagColor,
} from "@/lib/tags"
import { appStore } from "@/state/app-state"
import { useTags } from "@/state/use-tags"
import { TagChip } from "./tag-chip"

const COLOR_CHOICES: (TagColor | "gray")[] = ["gray", ...TAG_COLORS]

function streamersText(n: number): string {
  return `${n} streamer${n === 1 ? "" : "s"}`
}

// ManageTagsDialog lists every Tag with how many Streamers carry it, tracked
// or not, and renames, recolors, deletes and creates them. Any Tag control
// opens it through the store.
export function ManageTagsDialog() {
  const open = appStore((s) => s.manageTagsOpen)
  const { tags, supported } = useTags()
  const [newName, setNewName] = React.useState("")
  const [editing, setEditing] = React.useState<string | null>(null)
  const [draft, setDraft] = React.useState("")
  const [error, setError] = React.useState<string | null>(null)
  const [busy, setBusy] = React.useState(false)
  const [deleting, setDeleting] = React.useState<Tag | null>(null)
  const [merging, setMerging] = React.useState<{ from: string; into: string } | null>(null)

  if (!supported) return null
  const client = getDaemonClient()

  function setOpen(next: boolean) {
    appStore.getState().setManageTagsOpen(next)
    if (!next) {
      setNewName("")
      setEditing(null)
      setError(null)
    }
  }

  async function run(action: () => Promise<void>): Promise<boolean> {
    setBusy(true)
    setError(null)
    try {
      await action()
      return true
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return false
    } finally {
      setBusy(false)
    }
  }

  async function create() {
    const checked = checkTagName(newName)
    if ("error" in checked) {
      setError(checked.error)
      return
    }
    if (findTag(tags, checked.name)) {
      setError(`There's already a tag named “${findTag(tags, checked.name)?.name}”.`)
      return
    }
    if (await run(() => client.createTag(checked.name))) setNewName("")
  }

  async function rename(from: string) {
    const checked = checkTagName(draft)
    if ("error" in checked) {
      setError(checked.error)
      return
    }
    if (checked.name === from) {
      setEditing(null)
      return
    }
    const other = findTag(tags, checked.name)
    if (other && !sameTagName(other.name, from)) {
      setMerging({ from, into: other.name })
      return
    }
    const ok = await run(() => client.renameTag(from, checked.name, false))
    if (ok) {
      appStore.getState().followTagRename(from, checked.name)
      setEditing(null)
    }
  }

  async function merge() {
    if (!merging) return
    const { from, into } = merging
    setMerging(null)
    const ok = await run(() => client.renameTag(from, into, true))
    if (ok) {
      appStore.getState().followTagRename(from, into)
      setEditing(null)
    }
  }

  async function remove() {
    if (!deleting) return
    const { name } = deleting
    setDeleting(null)
    if (await run(() => client.deleteTag(name))) appStore.getState().followTagDelete(name)
  }

  return (
    <>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>Tags</DialogTitle>
            <DialogDescription>
              Tags group your streamers. A change here applies everywhere the tag is used.
            </DialogDescription>
          </DialogHeader>

          <form
            className="flex items-center gap-2"
            onSubmit={(e) => {
              e.preventDefault()
              void create()
            }}
          >
            <Input
              placeholder="New tag"
              value={newName}
              maxLength={80}
              onChange={(e) => setNewName(e.target.value)}
            />
            <Button type="submit" variant="outline" disabled={busy || newName.trim() === ""}>
              <Plus />
              New tag
            </Button>
          </form>

          {error && <p className="text-sm text-destructive">{error}</p>}

          {tags.length === 0 ? (
            <p className="py-4 text-center text-sm text-muted-foreground">
              No tags yet. Create one here, or add tags to a streamer from its options.
            </p>
          ) : (
            <ul className="-mx-1 flex max-h-[50vh] flex-col overflow-y-auto">
              {tags.map((t) => (
                <li
                  key={t.name}
                  className="flex items-center gap-2 rounded-md px-1 py-1.5 hover:bg-accent/50"
                >
                  {editing === t.name ? (
                    <form
                      className="flex min-w-0 flex-1 items-center gap-2"
                      onSubmit={(e) => {
                        e.preventDefault()
                        void rename(t.name)
                      }}
                    >
                      <Input
                        autoFocus
                        aria-label={`New name for ${t.name}`}
                        className="h-7"
                        value={draft}
                        maxLength={80}
                        onChange={(e) => setDraft(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Escape") {
                            e.stopPropagation()
                            setEditing(null)
                          }
                        }}
                      />
                      <Button type="submit" size="sm" disabled={busy}>
                        Rename
                      </Button>
                      <Button type="button" size="sm" variant="ghost" onClick={() => setEditing(null)}>
                        Cancel
                      </Button>
                    </form>
                  ) : (
                    <>
                      <div className="min-w-0 flex-1">
                        <TagChip name={t.name} color={t.color} />
                      </div>
                      <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
                        {streamersText(t.streamers.length)}
                      </span>
                      <Select
                        value={tagColorKey(t.color)}
                        onValueChange={(c) =>
                          void run(() => client.setTagColor(t.name, !c || c === "gray" ? "" : c))
                        }
                      >
                        <SelectTrigger size="sm" className="w-24" aria-label={`Color of ${t.name}`}>
                          <SelectValue>
                            {(c: TagColor | "gray" | null) => tagColorLabel(c ?? "gray")}
                          </SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                          {COLOR_CHOICES.map((c) => (
                            <SelectItem key={c} value={c}>
                              <TagChip name={tagColorLabel(c)} color={c === "gray" ? undefined : c} />
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        aria-label={`Rename ${t.name}`}
                        onClick={() => {
                          setError(null)
                          setDraft(t.name)
                          setEditing(t.name)
                        }}
                      >
                        <Pencil />
                      </Button>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="text-destructive hover:text-destructive"
                        aria-label={`Delete ${t.name}`}
                        onClick={() => setDeleting(t)}
                      >
                        <Trash2 />
                      </Button>
                    </>
                  )}
                </li>
              ))}
            </ul>
          )}
        </DialogContent>
      </Dialog>

      <AlertDialog open={deleting !== null} onOpenChange={(o) => !o && setDeleting(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete the tag “{deleting?.name}”?</AlertDialogTitle>
            <AlertDialogDescription>
              {deleting && deleting.streamers.length === 1
                ? "1 streamer loses it. The streamer and its recordings stay."
                : deleting && deleting.streamers.length > 1
                  ? `${streamersText(deleting.streamers.length)} lose it. The streamers and their recordings stay.`
                  : "No streamer has it."}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction className="bg-destructive" onClick={() => void remove()}>
              Delete tag
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={merging !== null} onOpenChange={(o) => !o && setMerging(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Merge “{merging?.from}” into “{merging?.into}”?</AlertDialogTitle>
            <AlertDialogDescription>
              There's already a tag named “{merging?.into}”. Every streamer tagged “{merging?.from}”
              gets “{merging?.into}” instead, and “{merging?.from}” goes away.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => void merge()}>Merge</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
