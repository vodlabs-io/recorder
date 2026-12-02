import { Trans, useTranslation } from "react-i18next"
import type { TFunction } from "i18next"
import { useState } from "react"
import { ChevronDown, ChevronRight } from "lucide-react"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Checkbox } from "@/components/ui/checkbox"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { OutputTemplateInput } from "@/components/output-template-input"
import { FolderDatalist, useFolderSuggestions } from "@/lib/folder-suggestions"

// Per-streamer overrides that can be left to inherit the global default.
export type TriState = "inherit" | "on" | "off"

function deletePartFilesLabel(value: TriState, t: TFunction<"streamer", "options">): string {
  switch (value) {
    case "inherit":
      return t("deleteParts.inherit")
    case "on":
      return t("deleteParts.on")
    case "off":
      return t("deleteParts.off")
  }
}

// The set of per-streamer recording options shared by the "Add streamer" and
// "Streamer options" dialogs. The caller owns the state; this component only
// renders the fields so both dialogs stay in lockstep. When `collapsibleAdvanced`
// is set, everything below Monitor is tucked behind an "Advanced options" toggle
// (the add flow); otherwise all fields are shown inline (the edit flow).
//
// An empty Variant/Output template means "inherit the global default"; callers
// pass that default as the *Placeholder so the field shows what it resolves to.
export function StreamerOptionFields({
  monitor,
  onMonitorChange,
  variant,
  onVariantChange,
  outputTemplate,
  onOutputTemplateChange,
  deletePartFiles,
  onDeletePartFilesChange,
  splitSize,
  onSplitSizeChange,
  splitDuration,
  onSplitDurationChange,
  archiveDir,
  onArchiveDirChange,
  variantPlaceholder = "",
  outputTemplatePlaceholder,
  splitSizePlaceholder,
  splitDurationPlaceholder,
  archiveDirPlaceholder,
  collapsibleAdvanced = false,
  container = false,
  monitorLockedReason,
}: {
  monitor: boolean
  onMonitorChange: (value: boolean) => void
  variant: string
  onVariantChange: (value: string) => void
  outputTemplate: string
  onOutputTemplateChange: (value: string) => void
  deletePartFiles: TriState
  onDeletePartFilesChange: (value: TriState) => void
  splitSize: string
  onSplitSizeChange: (value: string) => void
  splitDuration: string
  onSplitDurationChange: (value: string) => void
  archiveDir: string
  onArchiveDirChange: (value: string) => void
  variantPlaceholder?: string
  outputTemplatePlaceholder?: string
  splitSizePlaceholder?: string
  splitDurationPlaceholder?: string
  archiveDirPlaceholder?: string
  collapsibleAdvanced?: boolean
  // When the daemon runs in Docker, an archive folder must be a container path
  // inside a mounted volume; surface that next to the field.
  container?: boolean
  // Set to lock the Monitor checkbox and say why. Switching monitoring off
  // means "record once", which the daemon only accepts for a streamer that is
  // live and recording; the edit dialog passes a reason when it isn't.
  monitorLockedReason?: string
}) {
  const { t } = useTranslation("streamer", { keyPrefix: "options" })
  const { t: ts } = useTranslation("streamer")
  const [showAdvanced, setShowAdvanced] = useState(false)
  const folders = useFolderSuggestions()

  const advancedFields = (
    <>
      {/* Variant */}
      <div className="grid grid-cols-3 items-center gap-x-4 gap-y-1">
        <Label className="justify-end text-right">{t("variant")}</Label>
        <Input
          className="col-span-2"
          placeholder={variantPlaceholder}
          value={variant}
          onChange={(e) => onVariantChange(e.target.value)}
        />
        <div className="col-span-2 col-start-2 text-xs text-muted-foreground">
          {t("variantHint")}
        </div>
      </div>

      {/* Output template */}
      <div className="grid grid-cols-3 items-center gap-x-4 gap-y-1">
        <Label className="justify-end text-right">{t("template")}</Label>
        <OutputTemplateInput
          className="col-span-2"
          value={outputTemplate}
          onChange={onOutputTemplateChange}
          placeholder={outputTemplatePlaceholder}
        />
        <div className="col-span-2 col-start-2 text-xs text-muted-foreground">
          {t("templateHint")}
        </div>
      </div>

      {/* Delete part files */}
      <div className="grid grid-cols-3 items-center gap-x-4">
        <Label className="justify-end text-right">{t("deletePartsLabel")}</Label>
        <Select
          value={deletePartFiles}
          onValueChange={(v) => onDeletePartFilesChange(v as TriState)}
        >
          <SelectTrigger className="col-span-2">
            <SelectValue>
              {(value: TriState) => deletePartFilesLabel(value, t)}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="inherit">{t("deleteParts.inherit")}</SelectItem>
            <SelectItem value="on">{t("deleteParts.on")}</SelectItem>
            <SelectItem value="off">{t("deleteParts.off")}</SelectItem>
          </SelectContent>
        </Select>
      </div>

      {/* Max file size */}
      <div className="grid grid-cols-3 items-center gap-x-4 gap-y-1">
        <Label className="justify-end text-right">{t("splitSize")}</Label>
        <Input
          className="col-span-2"
          placeholder={splitSizePlaceholder ?? ts("off")}
          value={splitSize}
          onChange={(e) => onSplitSizeChange(e.target.value)}
        />
        <div className="col-span-2 col-start-2 text-xs text-muted-foreground">
          {t("splitSizeHint")}
        </div>
      </div>

      {/* Max duration */}
      <div className="grid grid-cols-3 items-center gap-x-4 gap-y-1">
        <Label className="justify-end text-right">{t("splitDuration")}</Label>
        <Input
          className="col-span-2"
          placeholder={splitDurationPlaceholder ?? ts("off")}
          value={splitDuration}
          onChange={(e) => onSplitDurationChange(e.target.value)}
        />
        <div className="col-span-2 col-start-2 text-xs text-muted-foreground">
          {t("splitDurationHint")}
        </div>
      </div>

      {/* Archive folder */}
      <div className="grid grid-cols-3 items-center gap-x-4 gap-y-1">
        <Label className="justify-end text-right">{t("archive")}</Label>
        <Input
          className="col-span-2"
          placeholder={archiveDirPlaceholder ?? t("globalDefault")}
          value={archiveDir}
          onChange={(e) => onArchiveDirChange(e.target.value)}
          list="streamer-archive-dir-folders"
        />
        <FolderDatalist id="streamer-archive-dir-folders" folders={folders} writableOnly />
        <div className="col-span-2 col-start-2 text-xs text-muted-foreground">
          {container ? (
            <Trans
              t={t}
              i18nKey="archiveHintContainer"
              values={{ path: "/archive/name", guide: "docs/docker.md" }}
              components={{ code: <code className="font-mono" /> }}
            />
          ) : (
            t("archiveHint")
          )}
        </div>
      </div>
    </>
  )

  return (
    <>
      {/* Monitor */}
      <div className="grid grid-cols-3 items-start gap-x-4">
        <Label className="justify-end pt-0.5 text-right">{t("monitor")}</Label>
        <div className="col-span-2 flex flex-col gap-1">
          <div className="flex items-center gap-3">
            <Checkbox
              checked={monitor}
              disabled={monitorLockedReason !== undefined}
              onCheckedChange={(v) => onMonitorChange(v === true)}
            />
            <span className="text-sm text-muted-foreground">
              {monitor ? t("monitorOn") : t("monitorOff")}
            </span>
          </div>
          {monitorLockedReason && (
            <span className="text-xs text-muted-foreground">
              {monitorLockedReason}
            </span>
          )}
        </div>
      </div>

      {collapsibleAdvanced ? (
        <div>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="px-1 text-muted-foreground"
            onClick={() => setShowAdvanced((v) => !v)}
          >
            {showAdvanced ? <ChevronDown /> : <ChevronRight />}
            {t("advanced")}
          </Button>

          {showAdvanced && (
            <div className="mt-3 space-y-5">{advancedFields}</div>
          )}
        </div>
      ) : (
        advancedFields
      )}
    </>
  )
}

export default StreamerOptionFields
