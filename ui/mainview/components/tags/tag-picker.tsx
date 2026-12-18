import * as React from "react"
import { Plus, Settings2 } from "lucide-react"
import { Button } from "@/components/ui/button"
import {
  Command,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from "@/components/ui/command"
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover"
import { checkTagName, compareTagNames, findTag, sameTagName } from "@/lib/tags"
import { appStore } from "@/state/app-state"
import { useTags } from "@/state/use-tags"
import { TagChip } from "./tag-chip"

// TagPicker edits a list of Tag names: pick existing Tags, or type a name and
// press Enter to add a new one, which the daemon creates on save. The chosen
// Tags show as chips with an ×.
export function TagPicker({
  value,
  onChange,
  disabled,
  addLabel = "Add tag",
}: {
  value: string[]
  onChange: (names: string[]) => void
  disabled?: boolean
  addLabel?: string
}) {
  const { tags } = useTags()
  const colorOf = (name: string) => findTag(tags, name)?.color

  return (
    <div className="flex min-h-8 flex-wrap items-center gap-1.5">
      {value.map((name) => (
        <TagChip
          key={name}
          name={name}
          color={colorOf(name)}
          onRemove={disabled ? undefined : () => onChange(value.filter((n) => n !== name))}
        />
      ))}
      <TagMenu
        selected={value}
        onToggle={(name) =>
          onChange(
            value.some((n) => sameTagName(n, name))
              ? value.filter((n) => !sameTagName(n, name))
              : [...value, name],
          )
        }
        trigger={
          <Button variant="outline" size="sm" className="h-7 px-2 text-xs" disabled={disabled}>
            <Plus className="size-3.5" />
            {addLabel}
          </Button>
        }
      />
    </div>
  )
}

// TagMenu is the popover list behind TagPicker and the Dashboard's bulk Add
// tag: every Tag, checked when in selected, and a "Create" entry for a typed
// name no Tag has. onToggle receives an existing Tag's stored name, or the new
// name as the daemon will store it.
export function TagMenu({
  selected,
  onToggle,
  trigger,
  closeOnPick = false,
  only,
}: {
  selected: string[]
  onToggle: (name: string) => void
  trigger: React.ReactElement
  // Closes after one pick, for a menu that acts at once.
  closeOnPick?: boolean
  // Limits the list to these Tags, with no "Create" entry.
  only?: string[]
}) {
  const { tags } = useTags()
  const [open, setOpen] = React.useState(false)
  const [query, setQuery] = React.useState("")

  const q = query.trim().toLowerCase()
  const known = only ? tags.filter((t) => only.some((n) => sameTagName(n, t.name))) : tags
  // Names chosen here but not created yet still list, so they can be unpicked.
  const pending = selected.filter((n) => !findTag(tags, n)).map((name) => ({ name, color: undefined }))
  const items = [...known, ...pending]
    .filter((t) => q === "" || t.name.toLowerCase().includes(q))
    .sort((a, b) => compareTagNames(a.name, b.name))
  const typed = only || q === "" ? null : checkTagName(query)
  const refusal = typed !== null && "error" in typed ? typed.error : null
  const createName =
    typed !== null && "name" in typed && !items.some((t) => sameTagName(t.name, typed.name))
      ? typed.name
      : null

  function pick(name: string) {
    onToggle(name)
    setQuery("")
    if (closeOnPick) setOpen(false)
  }

  function manage() {
    setOpen(false)
    setQuery("")
    appStore.getState().setManageTagsOpen(true)
  }

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next)
        if (!next) setQuery("")
      }}
    >
      <PopoverTrigger render={trigger} />
      <PopoverContent align="start" className="w-64 gap-0 p-0">
        <Command shouldFilter={false} className="rounded-lg!">
          <CommandInput
            placeholder={only ? "Find a tag…" : "Find or create a tag…"}
            value={query}
            onValueChange={setQuery}
          />
          <CommandList>
            {items.length > 0 && (
              <CommandGroup>
                {items.map((t) => (
                  <CommandItem
                    key={t.name}
                    value={`tag:${t.name}`}
                    data-checked={selected.some((n) => sameTagName(n, t.name))}
                    onSelect={() => pick(t.name)}
                  >
                    <TagChip name={t.name} color={t.color} />
                  </CommandItem>
                ))}
              </CommandGroup>
            )}
            {createName !== null && (
              <CommandGroup>
                <CommandItem value={`create:${createName}`} onSelect={() => pick(createName)}>
                  <Plus />
                  <span className="min-w-0 truncate">
                    Create “<bdi>{createName}</bdi>”
                  </span>
                </CommandItem>
              </CommandGroup>
            )}
            {refusal !== null && (
              <p className="px-3 py-2 text-xs text-muted-foreground">{refusal}</p>
            )}
            {items.length === 0 && createName === null && refusal === null && (
              <p className="px-3 py-2 text-xs text-muted-foreground">
                {only ? "No tags." : "No tags yet. Type a name to create one."}
              </p>
            )}
          </CommandList>
        </Command>
        <MenuFooter>
          <MenuFooterButton onClick={manage}>
            <Settings2 />
            Manage tags…
          </MenuFooterButton>
        </MenuFooter>
      </PopoverContent>
    </Popover>
  )
}

// MenuFooter holds the actions under a Tag list. They sit outside the list, so
// Enter in its search box only ever picks a Tag.
export function MenuFooter({ children }: { children: React.ReactNode }) {
  return <div className="flex flex-col border-t p-1">{children}</div>
}

export function MenuFooterButton({
  onClick,
  children,
}: {
  onClick: () => void
  children: React.ReactNode
}) {
  return (
    <button
      type="button"
      className="flex w-full cursor-default items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-hidden select-none hover:bg-muted focus-visible:bg-muted [&_svg]:size-4 [&_svg]:shrink-0"
      onClick={onClick}
    >
      {children}
    </button>
  )
}
