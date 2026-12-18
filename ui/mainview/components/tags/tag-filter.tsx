import * as React from "react"
import { Settings2, Tags, X } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Command,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import {
  EMPTY_TAG_FILTER,
  findTag,
  removeFromTagFilter,
  sameTagName,
  tagFilterActive,
  type TagFilter as TagFilterValue,
} from "@/lib/tags"
import { appStore } from "@/state/app-state"
import { useTags } from "@/state/use-tags"
import { TagChip } from "./tag-chip"
import { MenuFooter, MenuFooterButton } from "./tag-picker"

// TagFilter narrows a screen to what carries any of the chosen Tags, or none
// with Untagged. Each chosen Tag also shows beside the button as a chip with
// an ×, so a filter remembered from last time is never invisible. counts holds
// how many rows each Tag (by lowercased name) would show.
export function TagFilter({
  value,
  onChange,
  counts,
  untaggedCount,
}: {
  value: TagFilterValue
  onChange: (f: TagFilterValue) => void
  counts: ReadonlyMap<string, number>
  untaggedCount: number
}) {
  const { tags } = useTags()
  const [open, setOpen] = React.useState(false)
  const [query, setQuery] = React.useState("")
  const q = query.trim().toLowerCase()
  const shown = tags.filter((t) => q === "" || t.name.toLowerCase().includes(q))
  const active = tagFilterActive(value)
  const checked = (name: string) => value.tags.some((n) => sameTagName(n, name))

  function close() {
    setOpen(false)
    setQuery("")
  }

  function toggle(name: string) {
    onChange(
      checked(name)
        ? removeFromTagFilter(value, name)
        : { tags: [...value.tags, name], untagged: value.untagged },
    )
  }

  return (
    <>
      <Popover
        open={open}
        onOpenChange={(next) => {
          setOpen(next)
          if (!next) setQuery("")
        }}
      >
        <PopoverTrigger
          render={
            <Button variant="outline" size="sm" className="h-8">
              <Tags className="h-4 w-4" />
              Tags
            </Button>
          }
        />
        <PopoverContent align="start" className="w-64 gap-0 p-0">
          <Command shouldFilter={false} className="rounded-lg!">
            {tags.length > 6 && (
              <CommandInput placeholder="Find a tag…" value={query} onValueChange={setQuery} />
            )}
            <CommandList>
              <CommandGroup>
                {q === "" && (
                  <CommandItem
                    value="untagged"
                    data-checked={value.untagged}
                    onSelect={() => onChange({ tags: value.tags, untagged: !value.untagged })}
                  >
                    <span className="flex-1 text-muted-foreground italic">Untagged</span>
                    <Count n={untaggedCount} />
                  </CommandItem>
                )}
                {shown.map((t) => (
                  <CommandItem
                    key={t.name}
                    value={`tag:${t.name}`}
                    data-checked={checked(t.name)}
                    onSelect={() => toggle(t.name)}
                  >
                    <span className="flex min-w-0 flex-1">
                      <TagChip name={t.name} color={t.color} />
                    </span>
                    <Count n={counts.get(t.name.toLowerCase()) ?? 0} />
                  </CommandItem>
                ))}
                {tags.length === 0 && (
                  <p className="px-2 py-1.5 text-xs text-muted-foreground">
                    No tags yet. Add them to a streamer from its options.
                  </p>
                )}
              </CommandGroup>
            </CommandList>
          </Command>
          <MenuFooter>
            {active && (
              <MenuFooterButton
                onClick={() => {
                  onChange(EMPTY_TAG_FILTER)
                  close()
                }}
              >
                <X />
                Clear tag filter
              </MenuFooterButton>
            )}
            <MenuFooterButton
              onClick={() => {
                close()
                appStore.getState().setManageTagsOpen(true)
              }}
            >
              <Settings2 />
              Manage tags…
            </MenuFooterButton>
          </MenuFooter>
        </PopoverContent>
      </Popover>
      {value.untagged && (
        <TagChip
          name="Untagged"
          className="italic"
          removeLabel="Stop showing untagged"
          onRemove={() => onChange({ tags: value.tags, untagged: false })}
        />
      )}
      {value.tags.map((name) => (
        <TagChip
          key={name}
          name={name}
          color={findTag(tags, name)?.color}
          removeLabel={`Stop filtering by ${name}`}
          onRemove={() => onChange(removeFromTagFilter(value, name))}
        />
      ))}
    </>
  )
}

function Count({ n }: { n: number }) {
  return <span className="text-xs tabular-nums text-muted-foreground">{n}</span>
}
