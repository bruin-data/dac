export const YEAR_MONTH_RE = /^\d{4}-\d{2}$/;
export const ISO_DATE_RE = /^\d{4}-\d{2}-\d{2}(?:[ T].+)?$/;

const OFFSET_RE = /(?:Z|[+-]\d{2}(?::?\d{2})?)$/;

// Chart date strings as epoch ms; timestamps without an offset read as UTC, like date-only strings.
export function parseChartDate(value: unknown): number | undefined {
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? undefined : value.getTime();
  if (typeof value !== "string") return undefined;
  const s = value.trim();
  if (YEAR_MONTH_RE.test(s)) return Date.parse(`${s}-01`);
  if (!ISO_DATE_RE.test(s)) return undefined;
  let iso = s.replace(" ", "T");
  if (iso.length > 10) {
    iso = iso.replace(/([+-]\d{2})$/, "$1:00");
    if (!OFFSET_RE.test(iso)) iso += "Z";
  }
  const t = Date.parse(iso);
  return Number.isNaN(t) ? undefined : t;
}
