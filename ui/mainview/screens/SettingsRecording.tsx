import { useTranslation } from "react-i18next"
import type { TFunction } from "i18next"
import { Input } from "@/components/ui/input"
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select"
import { SettingsRow, SettingsHint } from "@/components/settings-row"
import { SettingsConfigForm } from "@/components/settings-config-form"
import { useUserConfig } from "@/hooks/use-user-config"

// resumeChoices are the offered resume windows. A value set by hand in
// config.toml is shown as its own entry.
function resumeChoices(current: string, t: TFunction<["settings", "common"]>): { value: string; label: string }[] {
  const choices = [
    { value: "off", label: t("settings:recording.resumeOff") },
    { value: "2m", label: t("common:duration.minutes", { count: 2 }) },
    { value: "5m", label: t("common:duration.minutes", { count: 5 }) },
    {
      value: "15m",
      label: t("settings:recording.resumeDefault", { length: t("common:duration.minutes", { count: 15 }) }),
    },
    { value: "30m", label: t("common:duration.minutes", { count: 30 }) },
    { value: "1h", label: t("common:duration.hours", { count: 1 }) },
  ]
  if (!current || choices.some((c) => c.value === current)) {
    return choices
  }
  return [...choices, { value: current, label: current }]
}

// How streams are captured: the default quality, the limits that split a
// long recording into multiple VOD files, and how long an interrupted
// recording waits to resume.
export function SettingsRecording() {
  const { t } = useTranslation(["settings", "common"])
  const form = useUserConfig()
  const { update } = form

  return (
    <SettingsConfigForm form={form}>
      {(cfg) => (
        <>
          <SettingsRow
            label={t("recording.variant")}
            control={
              <Input
                value={cfg.variant}
                onChange={(e) => update({ variant: e.target.value })}
              />
            }
          >
            <SettingsHint>{t("recording.variantHint")}</SettingsHint>
          </SettingsRow>

          <SettingsRow
            label={t("recording.splitSize")}
            control={
              <Input
                placeholder={t("recording.splitSizePlaceholder")}
                value={cfg.split_size}
                onChange={(e) => update({ split_size: e.target.value })}
              />
            }
          >
            <SettingsHint>{t("recording.splitSizeHint")}</SettingsHint>
          </SettingsRow>

          <SettingsRow
            label={t("recording.splitDuration")}
            control={
              <Input
                placeholder={t("recording.splitDurationPlaceholder")}
                value={cfg.split_duration}
                onChange={(e) => update({ split_duration: e.target.value })}
              />
            }
          >
            <SettingsHint>{t("recording.splitDurationHint")}</SettingsHint>
          </SettingsRow>

          <SettingsRow
            label={t("recording.resume")}
            control={
              <Select
                value={cfg.resume_window || "off"}
                onValueChange={(v) => update({ resume_window: v ?? "off" })}
              >
                <SelectTrigger className="h-9 w-48">
                  <SelectValue placeholder={t("recording.resumeWindow")}>
                    {(value: string | null) =>
                      resumeChoices(cfg.resume_window, t).find((c) => c.value === value)
                        ?.label ?? value
                    }
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {resumeChoices(cfg.resume_window, t).map((c) => (
                    <SelectItem key={c.value} value={c.value}>
                      {c.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            }
          >
            <SettingsHint>{t("recording.resumeHint")}</SettingsHint>
          </SettingsRow>
        </>
      )}
    </SettingsConfigForm>
  )
}

export default SettingsRecording
