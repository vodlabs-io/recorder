import { Fragment, useState } from "react"
import { Trans, useTranslation } from "react-i18next"
import { Link } from "react-router-dom"
import { Button } from "@/components/ui/button"
import { Checkbox } from "@/components/ui/checkbox"
import { Input } from "@/components/ui/input"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import { Folder, Undo2 } from "lucide-react"
import { SettingsRow, SettingsHint } from "@/components/settings-row"
import { SettingsConfigForm } from "@/components/settings-config-form"
import {
  OutputTemplateInput,
  DEFAULT_OUTPUT_TEMPLATE,
} from "@/components/output-template-input"
import { useUserConfig } from "@/hooks/use-user-config"
import { getDaemonClient } from "@/lib/daemon"
import { StorageCard } from "@/components/storage-space"
import { FolderDatalist, useFolderSuggestions } from "@/lib/folder-suggestions"

// Where recordings land: the download folder, the folder layout inside it, and
// the optional archive folder they are moved to afterwards.
//
// Read-only scan folders are deliberately not edited here — this tab is about
// where recordings are written, and a list that grows with every retired disk
// would bury the two settings that decide that. They live in the VOD Archive's
// Folders popover, next to the counts and availability that say whether adding
// one worked.
// The template variables the help lists without a description.
const TEMPLATE_GROUPS = [
  "{date} {time} {utc_offset} {timestamp}",
  "{year} {month} {day} {hour} {minute} {second}",
]

export function SettingsFiles() {
  const { t } = useTranslation("settings", { keyPrefix: "files" })
  const templateRows = [
    ["{platform}", t("templatePlatform")],
    ["{username}", t("templateUsername")],
    ["{session_id}", t("templateSessionId")],
    ["{datetime}", t("templateDatetime")],
  ]
  const form = useUserConfig()
  const { cfg, update, container, canChoose } = form
  const folders = useFolderSuggestions()

  // Whether the archive folder row is revealed. A saved config with a path set
  // opens it; the local override lets the box be ticked before a path is typed,
  // which no config value can represent. Unticking clears the path, so the
  // derived fallback matches again after a save.
  const [archiveShown, setArchiveShown] = useState<boolean | null>(null)
  const archiveEnabled = archiveShown ?? (cfg?.archive_dir ?? "") !== ""

  function toggleArchive(on: boolean) {
    setArchiveShown(on)
    if (!on) update({ archive_dir: "" })
  }

  async function chooseDownloadFolder() {
    const dir = await getDaemonClient().chooseDirectory(cfg?.download_dir)
    if (dir) update({ download_dir: dir })
  }

  const scanCount = cfg?.scan_dirs?.length ?? 0

  async function chooseArchiveFolder() {
    const dir = await getDaemonClient().chooseDirectory(cfg?.archive_dir)
    if (dir) update({ archive_dir: dir })
  }

  return (
    <SettingsConfigForm form={form} header={<StorageCard />}>
      {(cfg) => (
        <>
          <SettingsRow
            label={t("downloadFolder")}
            control={
              canChoose || container ? (
                <p className="wrap-break-word text-sm text-muted-foreground">
                  {cfg.download_dir || t("noFolder")}
                </p>
              ) : (
                <Input
                  value={cfg.download_dir}
                  onChange={(e) => update({ download_dir: e.target.value })}
                />
              )
            }
          >
            {canChoose && (
              <Button
                type="button"
                variant="outline"
                onClick={chooseDownloadFolder}
              >
                <Folder />
                <span>{t("chooseFolder")}</span>
              </Button>
            )}
            <SettingsHint>
              {container
                ? t("downloadContainerHint", { file: "compose.yaml" })
                : t("downloadHint")}
            </SettingsHint>
          </SettingsRow>

          <SettingsRow
            label={t("moveRecordings")}
            control={
              <Checkbox
                checked={archiveEnabled}
                onCheckedChange={(v) => toggleArchive(v === true)}
              />
            }
          >
          </SettingsRow>

          {archiveEnabled && (
            <SettingsRow
              label={t("archiveFolder")}
              control={
                <div className="flex items-center gap-2">
                  <Input
                    className="flex-1"
                    placeholder={t("archivePlaceholder")}
                    value={cfg.archive_dir}
                    onChange={(e) => update({ archive_dir: e.target.value })}
                    list="archive-dir-folders"
                  />
                  <FolderDatalist id="archive-dir-folders" folders={folders} writableOnly />
                  {canChoose && (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-9"
                      onClick={chooseArchiveFolder}
                    >
                      <Folder className="h-4 w-4" />
                    </Button>
                  )}
                </div>
              }
            >
              <SettingsHint>{t("archiveHint")}</SettingsHint>
              {container && (
                <SettingsHint>
                  <Trans
                    t={t}
                    i18nKey="archiveContainerHint"
                    values={{
                      file: "compose.yaml",
                      mount: "- /host/path:/archive",
                      path: "/archive",
                      guide: "docs/docker.md",
                    }}
                    components={{ code: <code className="font-mono text-xs" /> }}
                  />
                </SettingsHint>
              )}
            </SettingsRow>
          )}

          <SettingsRow
            label={t("otherFolders")}
            control={
              <p className="text-sm text-muted-foreground">
                {scanCount === 0 ? t("noScanFolders") : t("scanFolders", { count: scanCount })}
              </p>
            }
          >
            <SettingsHint>
              <Trans
                t={t}
                i18nKey="otherFoldersHint"
                components={{ a: <Link className="underline underline-offset-2" to="/vods" /> }}
              />
            </SettingsHint>
          </SettingsRow>

          <SettingsRow
            label={t("lowSpace")}
            control={
              <div className="flex items-center gap-2">
                <Input
                  type="number"
                  min={0}
                  className="w-28"
                  value={cfg.low_space_warn_gb}
                  onChange={(e) =>
                    update({ low_space_warn_gb: Number(e.target.value) || 0 })
                  }
                />
                <span className="text-sm text-muted-foreground">{t("gb")}</span>
              </div>
            }
          >
            <SettingsHint>{t("lowSpaceHint")}</SettingsHint>
          </SettingsRow>

          <SettingsRow
            label={t("template")}
            control={
              <div className="flex items-center gap-2">
                <OutputTemplateInput
                  className="flex-1"
                  value={cfg.output_template}
                  onChange={(v) => update({ output_template: v })}
                />
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="h-9"
                        onClick={() =>
                          update({ output_template: DEFAULT_OUTPUT_TEMPLATE })
                        }
                      >
                        <Undo2 className="h-4 w-4" />
                      </Button>
                    }
                  />
                  <TooltipContent>{t("templateReset")}</TooltipContent>
                </Tooltip>
              </div>
            }
          >
            <SettingsHint>
              <p>{t("templateIntro")}</p>
              {/* A blank line, then each variable in a 14-character column. */}
              <div className="grid grid-cols-[14ch_1fr] pt-4 font-mono text-xs">
                {templateRows.map(([name, text]) => (
                  <Fragment key={name}>
                    <span>{name}</span>
                    <span>{text}</span>
                  </Fragment>
                ))}
                {TEMPLATE_GROUPS.map((g) => (
                  <span key={g} className="col-span-2">
                    {g}
                  </span>
                ))}
              </div>
              <p>
                {t("templateUnique", {
                  sessionId: "{session_id}",
                  datetime: "{datetime}",
                  timestamp: "{timestamp}",
                })}
              </p>
            </SettingsHint>
          </SettingsRow>
        </>
      )}
    </SettingsConfigForm>
  )
}

export default SettingsFiles
