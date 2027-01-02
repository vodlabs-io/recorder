import { useState } from "react"
import { EyeOff, Share2 } from "lucide-react"
import {
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@/components/ui/dropdown-menu"
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { VOD } from "@/lib/daemon"
import { platformDisplayName } from "@/data/supported-platforms"
import {
  canShare,
  countShares,
  GROUP_LABELS,
  reasonLabel,
  scopeExclusion,
  shareFilterLabel,
  shareSentence,
  type ShareFilter,
  type ShareGroup,
  type ShareInfo,
  type ShareScope,
} from "@/lib/sharing"
import { cn } from "@/lib/utils"
import { Level } from "./cleanup"

// OnShare shares VODs again (on) or keeps them out, at one scope: this VOD,
// its streamer, or its platform.
export type OnShare = (session: VOD, scope: ShareScope, on: boolean) => void | Promise<void>

// SharedIcon marks a VOD that is listed on vod.garden; nothing for the rest.
export function SharedIcon({ share, className }: { share?: ShareInfo; className?: string }) {
  if (share?.state !== "listed") return null
  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <span
            className={cn("inline-flex items-center text-muted-foreground", className)}
            aria-label="Shared on vod.garden"
          >
            <Share2 className="h-3.5 w-3.5" />
          </span>
        }
      />
      <TooltipContent>Shared on vod.garden</TooltipContent>
    </Tooltip>
  )
}

const GROUPS: ShareGroup[] = ["shared", "progress", "not_shared"]

// ShareFilterSelect narrows the archive by where its VODs stand with Sharing.
// counts is null until the daemon has answered.
export function ShareFilterSelect({
  value,
  onChange,
  counts,
}: {
  value: ShareFilter
  onChange: (f: ShareFilter) => void
  counts: ReturnType<typeof countShares> | null
}) {
  return (
    <Select value={value} onValueChange={(v) => onChange((v as ShareFilter | null) ?? "all")}>
      <SelectTrigger className="h-8 max-w-64" aria-label="Sharing">
        <Share2 className="h-4 w-4" />
        <SelectValue>{(v: ShareFilter | null) => shareFilterLabel(v ?? "all")}</SelectValue>
      </SelectTrigger>
      <SelectContent className="min-w-64">
        <SelectGroup>
          <SelectItem value="all">All VODs</SelectItem>
          {GROUPS.map((g) => (
            <SelectItem key={g} value={g}>
              {GROUP_LABELS[g]} <Count n={counts?.groups[g]} />
            </SelectItem>
          ))}
        </SelectGroup>
        {counts && counts.reasons.length > 0 && (
          <>
            <SelectSeparator />
            <SelectGroup>
              <SelectLabel>Why not shared</SelectLabel>
              {counts.reasons.map(({ reason, count }) => (
                <SelectItem key={reason} value={`not_shared:${reason}`}>
                  {reasonLabel(reason)} <Count n={count} />
                </SelectItem>
              ))}
            </SelectGroup>
          </>
        )}
      </SelectContent>
    </Select>
  )
}

function Count({ n }: { n?: number }) {
  if (n === undefined) return null
  return <span className="self-center text-xs text-muted-foreground tabular-nums">{n.toLocaleString()}</span>
}

// shareLevels lists the scopes a VOD offers, with the words to keep it out and
// to share it again. A VOD that can't be shared for another reason leaves out
// its own scope.
function shareLevels(s: VOD, share?: ShareInfo): { scope: ShareScope; stop: string; again: string }[] {
  const platform = platformDisplayName(s.platform)
  const levels: { scope: ShareScope; stop: string; again: string }[] = [
    { scope: "vod", stop: "Don't share this recording", again: "Share this recording again" },
    {
      scope: "streamer",
      stop: `Don't share ${s.username}'s recordings`,
      again: `Share ${s.username}'s recordings again`,
    },
    { scope: "platform", stop: `Don't share ${platform} recordings`, again: `Share ${platform} recordings again` },
  ]
  return levels.filter(
    (l) =>
      scopeExclusion(s, l.scope) !== null &&
      (l.scope !== "vod" || !share || canShare(share) || share.excluded.includes("vod")),
  )
}

// ShareMenu is a card's Sharing submenu: where the VOD stands, and what to
// keep out or share again.
export function ShareMenu({ session, share, onShare }: { session: VOD; share?: ShareInfo; onShare: OnShare }) {
  const levels = shareLevels(session, share)
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <Share2 className="h-4 w-4" /> Sharing
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="max-w-72 min-w-56">
        <DropdownMenuGroup>
          <DropdownMenuLabel className="font-normal">{shareSentence(share)}</DropdownMenuLabel>
        </DropdownMenuGroup>
        {levels.length > 0 && <DropdownMenuSeparator />}
        {levels.map((l) =>
          share?.excluded.includes(l.scope) ? (
            <DropdownMenuItem key={l.scope} onClick={() => void onShare(session, l.scope, true)}>
              <Share2 className="h-4 w-4" /> {l.again}
            </DropdownMenuItem>
          ) : (
            <DropdownMenuItem key={l.scope} onClick={() => void onShare(session, l.scope, false)}>
              <EyeOff className="h-4 w-4" /> {l.stop}
            </DropdownMenuItem>
          ),
        )}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  )
}

// SharingSection is the info sheet's view of a VOD's standing, with a switch
// per scope. Each switch changes only its own exclusion: turning the
// streamer's back on leaves this recording's own as it was.
export function SharingSection({
  session: s,
  share,
  onShare,
}: {
  session: VOD
  share?: ShareInfo
  onShare: OnShare
}) {
  const [busy, setBusy] = useState(false)
  const labels: Record<ShareScope, string> = {
    vod: "Share this recording",
    streamer: `Share ${s.username}'s recordings`,
    platform: `Share ${platformDisplayName(s.platform)} recordings`,
  }
  return (
    <div className="space-y-2 text-sm">
      <p className="text-muted-foreground">{shareSentence(share)}</p>
      {shareLevels(s, share).map(({ scope }) => (
        <Level
          key={scope}
          label={labels[scope]}
          checked={!share?.excluded.includes(scope)}
          disabled={busy || !share}
          onChange={async (on) => {
            setBusy(true)
            await onShare(s, scope, on)
            setBusy(false)
          }}
        />
      ))}
    </div>
  )
}
