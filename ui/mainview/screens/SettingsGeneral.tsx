import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Card, CardContent } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch"
import { SettingsRow, SettingsHint } from "@/components/settings-row"
import { useTheme, Theme } from "@/components/theme-provider"
import { getDaemonClient } from "@/lib/daemon"
import { refreshErrorReports, setErrorReports, useErrorReports } from "@/lib/error-reports"
import { PrivacyLink } from "@/components/error-reports-banner"
import { hasPlayerChoice, useDefaultPlayer, type Player } from "@/lib/play-vod"
import { appStore } from "../state/app-state"
import { defaultVariables } from "@shared/i18n/languages"

const appName = defaultVariables.app

function SettingsGeneral() {
  const { t } = useTranslation("settings", { keyPrefix: "general" })
  const { theme, setTheme } = useTheme()
  const player = useDefaultPlayer()
  // Read from the OS, not from a setting of ours: the user can turn this off
  // in their system settings, and the switch has to show what will happen
  // rather than what was last asked for. null until the first read answers.
  const [startAtLogin, setStartAtLogin] = useState<boolean | null>(null)
  const [supported, setSupported] = useState(false)
  const [busy, setBusy] = useState(false)
  // The daemon's answer to sending error reports; null until it has been read.
  const reports = useErrorReports()

  useEffect(() => {
    getDaemonClient()
      .getStartAtLogin()
      .then((s) => {
        setSupported(s.supported)
        setStartAtLogin(s.enabled)
      })
      .catch(() => setSupported(false))
    void refreshErrorReports()
  }, [])

  function handleChangeTheme(theme: Theme) {
    setTheme(theme)
    appStore.getState().persistPrefs({ theme })
  }

  async function handleStartAtLogin(enabled: boolean) {
    setBusy(true)
    try {
      const s = await getDaemonClient().setStartAtLogin(enabled)
      setSupported(s.supported)
      setStartAtLogin(s.enabled)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mx-auto my-4 flex w-full max-w-table px-4">
      <Card className="w-full">
        <CardContent className="flex">
          <div className="space-y-6">
            <SettingsRow
              label={t("theme")}
              control={
                <Select<Theme>
                  value={theme}
                  onValueChange={(value) => value && handleChangeTheme(value)}
                >
                  <SelectTrigger>
                    <SelectValue className="capitalize" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="light">{t("themeLight")}</SelectItem>
                    <SelectItem value="dark">{t("themeDark")}</SelectItem>
                    <SelectItem value="system">{t("themeSystem")}</SelectItem>
                  </SelectContent>
                </Select>
              }
            >
              <SettingsHint>{t("themeHint")}</SettingsHint>
            </SettingsRow>

            {hasPlayerChoice() && (
              <SettingsRow
                label={t("player")}
                control={
                  <Select<Player>
                    value={player}
                    onValueChange={(value) => value && appStore.getState().persistPrefs({ player: value })}
                  >
                    <SelectTrigger>
                      <SelectValue>
                        {(value: Player) => (value === "os" ? t("playerSystem") : appName)}
                      </SelectValue>
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="app">{appName}</SelectItem>
                      <SelectItem value="os">{t("playerSystem")}</SelectItem>
                    </SelectContent>
                  </Select>
                }
              >
                <SettingsHint>{t("playerHint")}</SettingsHint>
              </SettingsRow>
            )}

            {supported && (
              <SettingsRow
                label={t("startAtLogin")}
                control={
                  <Switch
                    checked={startAtLogin ?? false}
                    disabled={busy || startAtLogin === null}
                    onCheckedChange={handleStartAtLogin}
                  />
                }
              >
                <SettingsHint>{t("startAtLoginHint")}</SettingsHint>
              </SettingsRow>
            )}

            {reports?.available && (
              <SettingsRow
                label={t("errorReports")}
                control={
                  <Switch
                    checked={reports.enabled === true}
                    onCheckedChange={(on) => void setErrorReports(on)}
                  />
                }
              >
                <SettingsHint>
                  {t("errorReportsHint")}{" "}
                  <PrivacyLink />
                </SettingsHint>
              </SettingsRow>
            )}
          </div>
        </CardContent>
      </Card>
    </div>
  )
}

export default SettingsGeneral
