import type * as React from "react"
import { X } from "lucide-react"
import { tagChipClasses } from "@/lib/tags"
import { cn } from "@/lib/utils"

const PILL =
  "inline-flex h-5 max-w-40 min-w-0 shrink-0 items-center rounded-full px-2 text-xs font-medium whitespace-nowrap"

// TagChip is a Tag drawn as a tinted pill, never a dot: a dot beside a
// Streamer reads as its status. With onClick it is a button (filtering to the
// Tag); with onRemove it carries an × instead.
export function TagChip({
  name,
  color,
  onClick,
  onRemove,
  removeLabel,
  title,
  className,
}: {
  name: string
  color?: string
  onClick?: (e: React.MouseEvent) => void
  onRemove?: () => void
  removeLabel?: string
  title?: string
  className?: string
}) {
  // bdi keeps a right-to-left name from reordering what is drawn after it.
  const label = <bdi className="truncate">{name}</bdi>
  if (onRemove) {
    return (
      <span className={cn(PILL, "gap-0.5 pr-0.5", tagChipClasses(color), className)} title={title}>
        {label}
        <button
          type="button"
          aria-label={removeLabel ?? `Remove ${name}`}
          className="inline-flex size-4 shrink-0 items-center justify-center rounded-full outline-none hover:bg-black/10 focus-visible:ring-2 focus-visible:ring-ring/50 dark:hover:bg-white/15"
          onClick={onRemove}
        >
          <X className="size-3" />
        </button>
      </span>
    )
  }
  if (onClick) {
    return (
      <button
        type="button"
        title={title}
        className={cn(
          PILL,
          "cursor-pointer outline-none hover:brightness-95 focus-visible:ring-2 focus-visible:ring-ring/50 dark:hover:brightness-125",
          tagChipClasses(color),
          className,
        )}
        onClick={onClick}
      >
        {label}
      </button>
    )
  }
  return (
    <span className={cn(PILL, tagChipClasses(color), className)} title={title}>
      {label}
    </span>
  )
}
