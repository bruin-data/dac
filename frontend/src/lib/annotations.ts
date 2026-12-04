import type { DashStyle, WidgetData } from "../types/dashboard";

export interface ChartAnnotation {
  date: unknown;
  label: string;
  category?: string;
  color?: string;
  dash?: DashStyle;
}

/** Annotations that land on one x value; `snapped` marks those dated inside the bucket rather than on it. */
export interface PlacedAnnotations {
  x: unknown;
  items: (ChartAnnotation & { snapped: boolean })[];
}

export const annotationDataId = (name: string) => `annotations:${name}`;

// The server returns date, label, category, color and dash, in that order.
export function readAnnotations(data: WidgetData | undefined): ChartAnnotation[] {
  if (!data?.rows || data.error) return [];
  return data.rows.map(([date, label, category, color, dash]) => ({
    date,
    label: label == null ? "" : String(label),
    category: category == null ? undefined : String(category),
    color: typeof color === "string" ? color : undefined,
    dash: typeof dash === "string" ? dash as DashStyle : undefined,
  }));
}

const DATE_RE = /^\d{4}-\d{2}(?:-\d{2})?(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?)?(?:Z|[+-]\d{2}:?\d{2})?$/;
const DAY_MS = 86_400_000;

// Years and other bare numbers are left out: they can't be told apart from measures.
export function toTime(value: unknown): number | undefined {
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? undefined : value.getTime();
  if (typeof value !== "string") return undefined;
  const s = value.trim();
  if (!DATE_RE.test(s)) return undefined;
  let iso = s.length === 7 ? `${s}-01` : s.replace(" ", "T");
  // Timestamps without an offset read as UTC, like date-only strings do.
  if (iso.length > 10 && !/(?:Z|[+-]\d{2}:?\d{2})$/.test(iso)) iso += "Z";
  const t = Date.parse(iso);
  return Number.isNaN(t) ? undefined : t;
}

/**
 * Places each annotation on the x value whose bucket holds its date: the
 * latest x at or before it. Returns nothing when the x axis isn't all dates.
 */
export function placeAnnotations(xValues: unknown[], annotations: ChartAnnotation[]): Map<string, PlacedAnnotations> {
  const placed = new Map<string, PlacedAnnotations>();
  if (!annotations.length) return placed;
  const points: { x: unknown; t: number }[] = [];
  for (const x of xValues) {
    if (x == null) continue;
    const t = toTime(x);
    if (t === undefined) return placed;
    points.push({ x, t });
  }
  if (!points.length) return placed;
  points.sort((a, b) => a.t - b.t);
  const last = points[points.length - 1];
  const step = points.length > 1 ? last.t - points[points.length - 2].t : DAY_MS;

  for (const a of annotations) {
    const t = toTime(a.date);
    if (t === undefined || t < points[0].t || t >= last.t + step) continue;
    let lo = 0, hi = points.length - 1;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (points[mid].t <= t) lo = mid;
      else hi = mid - 1;
    }
    const point = points[lo];
    const key = String(point.x);
    const entry = placed.get(key) ?? { x: point.x, items: [] };
    entry.items.push({ ...a, snapped: point.t !== t });
    placed.set(key, entry);
  }
  return placed;
}
