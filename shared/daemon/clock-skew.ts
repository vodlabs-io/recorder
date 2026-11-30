// describeClockSkew says how far off this machine's clock is the way a person
// would: seconds under a minute, then to the minute, then to the hour once it
// is a day or more. It matches the daemon's wording for a refused add, so the
// banner and the add dialog name the same figure.
export function describeClockSkew(sec: number): string {
  const s = Math.abs(Math.round(sec));
  if (s < 60) return plural(s, "second");
  const minutes = Math.round(s / 60);
  if (minutes >= 24 * 60) {
    const hours = Math.round(minutes / 60);
    return join(plural(Math.floor(hours / 24), "day"), hours % 24, "hour");
  }
  const h = Math.floor(minutes / 60);
  if (h === 0) return plural(minutes, "minute");
  return join(plural(h, "hour"), minutes % 60, "minute");
}

function join(lead: string, n: number, unit: string): string {
  return n === 0 ? lead : `${lead} ${plural(n, unit)}`;
}

function plural(n: number, unit: string): string {
  return n === 1 ? `1 ${unit}` : `${n} ${unit}s`;
}
