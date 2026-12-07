export const YEAR_MONTH_RE = /^\d{4}-\d{2}$/;
export const ISO_DATE_RE = /^\d{4}-\d{2}-\d{2}(?:[ T].+)?$/;

const ZONE_RE = /(?:\s*UTC|Z|[+-]\d{2}(?::?\d{2})?)$/i;

// Chart date strings as epoch ms of their wall-clock time. The zone (Z, an offset or " UTC") is
// dropped, so a DATE axis and a timestamptz event from another session zone land on the same day.
export function parseChartDate(value: unknown): number | undefined {
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? undefined : value.getTime();
  if (typeof value !== "string") return undefined;
  const s = value.trim();
  if (!YEAR_MONTH_RE.test(s) && !ISO_DATE_RE.test(s)) return undefined;
  const iso = s.length === 7 ? `${s}-01` : s.length > 10 ? `${s.replace(" ", "T").replace(ZONE_RE, "")}Z` : s;
  const t = Date.parse(iso);
  return Number.isNaN(t) ? undefined : t;
}
