const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
  ["day", 86_400],
  ["hour", 3_600],
  ["minute", 60],
  ["second", 1],
];

/** "5 minutes ago" for an RFC 3339 time, in the given language; null when there is no valid time. */
export function lastSeenAgo(iso: string | undefined, now: number, locale: string): string | null {
  const at = iso ? Date.parse(iso) : NaN;
  if (Number.isNaN(at)) return null;
  const format = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  // Clocks of two computers differ a little; never say "in 5 seconds".
  const seconds = Math.max(0, Math.round((now - at) / 1000));
  if (seconds === 0) return format.format(0, "second");
  const [unit, size] = UNITS.find(([, size]) => seconds >= size)!;
  return format.format(-Math.floor(seconds / size), unit);
}
