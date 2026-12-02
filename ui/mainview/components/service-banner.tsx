import { Trans, useTranslation } from "react-i18next"
import { locale } from "@/i18n"
import { formatDate } from "@/i18n/format"
import { Ban, Clock, CloudOff, ListX } from "lucide-react"
import { Banner, PAGE_BANNER } from "@/components/banner"
import { appStore } from "@/state/app-state"
import { describeClockSkew } from "@shared/daemon/clock-skew"
import type { ServiceState } from "@shared/types"

// ServiceBanner explains a daemon that cannot reach the VodLabs service, is
// blocked from it, is refused by it for this machine's clock, or whose
// streamer list the service has refused.
//
// Whether a streamer is live is the service's answer, so while it is
// unreachable nothing is checked and no new recording can start — recordings
// already running carry on. Without this the app just shows everyone as they
// were last seen, which reads as a quiet evening rather than an outage.
export function ServiceBanner() {
  const { t } = useTranslation("banners")
  const service = appStore((s) => s.daemon.service)
  const registration = appStore((s) => s.daemon.registration)
  const blocked = appStore((s) => s.daemon.blocked)
  const blockedUntil = appStore((s) => s.daemon.blockedUntil)

  if (blocked) return <BlockedBanner until={blockedUntil} />

  // null until the daemon has written it; absence is not a problem. A daemon
  // that has never registered has its own banner, which says more.
  if (!service) return null
  if (registration && !registration.registered) return null
  // Ahead of the rest: a wrong clock is why every other call is failing.
  if (service.clock_skew_sec) return <ClockBanner skewSec={service.clock_skew_sec} />
  if (service.reachable) {
    return service.subscribe_error ? <SubscribeBanner service={service} /> : null
  }

  return (
    <Banner className={PAGE_BANNER} icon={CloudOff} align="start">
      <span className="font-medium">{t("service.unreachableTitle")}</span>
      <span className="text-muted-foreground"> {t("service.unreachableText")}</span>
      {service.error ? (
        <span className="mt-1 block text-xs text-muted-foreground">
          {t("lastError", { error: service.error })}
        </span>
      ) : null}
    </Banner>
  )
}

// BlockedBanner explains a recorder the service refuses outright. Nothing is
// checked meanwhile; the daemon asks again hourly and when the block ends.
function BlockedBanner({ until }: { until: number | null }) {
  const { t } = useTranslation("banners", { keyPrefix: "service" })
  const components = {
    title: <span className="font-medium" />,
    muted: <span className="text-muted-foreground" />,
  }
  return (
    <Banner tone="danger" className={PAGE_BANNER} icon={Ban} align="start">
      {until ? (
        <Trans
          t={t}
          i18nKey="blocked"
          values={{ date: formatDate(until * 1000, "dateTimeMedium") }}
          components={components}
        />
      ) : (
        <Trans t={t} i18nKey="blockedOpen" components={components} />
      )}
    </Banner>
  )
}

// ClockBanner explains a service that refuses every call because this
// machine's clock is wrong. The service only accepts requests stamped close to
// its own time, so until the clock is fixed nothing can be added or checked,
// and the app would otherwise just look empty. It clears on its own within a
// minute of the fix.
function ClockBanner({ skewSec }: { skewSec: number }) {
  const { t } = useTranslation("banners", { keyPrefix: "service" })
  return (
    <Banner tone="danger" className={PAGE_BANNER} icon={Clock} align="start">
      <span className="font-medium">{t("clockTitle")}</span>
      <span className="text-muted-foreground">
        {" "}
        {t("clockText", { skew: describeClockSkew(skewSec, locale()) })}
      </span>
    </Banner>
  )
}

// SubscribeBanner explains a streamer list the service has not accepted yet.
// Rows added since the last good subscribe would otherwise read "Monitoring"
// while nothing checks them.
function SubscribeBanner({ service }: { service: ServiceState }) {
  const { t } = useTranslation("banners")
  const retryAt = service.subscribe_retry_at ? new Date(service.subscribe_retry_at) : null
  return (
    <Banner className={PAGE_BANNER} icon={ListX} align="start">
      <span className="font-medium">
        {service.rate_limited ? t("service.rateLimited") : t("service.subscribeFailed")}
      </span>
      <span className="text-muted-foreground">
        {" "}
        {retryAt && retryAt.getTime() > Date.now()
          ? t("service.subscribeRetryAt", { time: formatDate(retryAt, "time") })
          : t("service.subscribeText")}
      </span>
      <span className="mt-1 block text-xs text-muted-foreground">
        {t("lastError", { error: service.subscribe_error ?? "" })}
      </span>
    </Banner>
  )
}

export default ServiceBanner
