// describeClockSkew says how far off this machine's clock is the way a person
// would: seconds under a minute, then to the minute, then to the hour once it
// is a day or more. It matches the daemon's wording for a refused add, so the
// banner and the add dialog name the same figure. Units are the locale's long
// ones: "10 hours 22 minutes" in English.
export function describeClockSkew(sec: number, locale = "en"): string {
  const unit = (n: number, u: "second" | "minute" | "hour" | "day") =>
    new Intl.NumberFormat(locale, { style: "unit", unit: u, unitDisplay: "long" }).format(n);
  const join = (lead: string, n: number, u: "hour" | "minute") =>
    n === 0 ? lead : new Intl.ListFormat(locale, { type: "unit", style: "narrow" }).format([lead, unit(n, u)]);
  const s = Math.abs(Math.round(sec));
  if (s < 60) return unit(s, "second");
  const minutes = Math.round(s / 60);
  if (minutes >= 24 * 60) {
    const hours = Math.round(minutes / 60);
    return join(unit(Math.floor(hours / 24), "day"), hours % 24, "hour");
  }
  const h = Math.floor(minutes / 60);
  if (h === 0) return unit(minutes, "minute");
  return join(unit(h, "hour"), minutes % 60, "minute");
}
