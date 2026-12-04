import type { DashStyle, WidgetData } from "../types/dashboard";
import { parseChartDate } from "./dates";

export interface ChartAnnotation {
  date: unknown;
  label: string;
  category?: string;
  color?: string;
  dash?: DashStyle;
}

// `snapped` marks annotations dated inside the bucket rather than on it.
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

const DAY_MS = 86_400_000;

// Each annotation lands on the latest x at or before its date; none when the x axis isn't all dates.
export function placeAnnotations(xValues: unknown[], annotations: ChartAnnotation[]): Map<string, PlacedAnnotations> {
  const placed = new Map<string, PlacedAnnotations>();
  if (!annotations.length) return placed;
  const points: { x: unknown; t: number }[] = [];
  for (const x of xValues) {
    if (x == null) continue;
    const t = parseChartDate(x);
    if (t === undefined) return placed;
    points.push({ x, t });
  }
  if (!points.length) return placed;
  points.sort((a, b) => a.t - b.t);
  const last = points[points.length - 1];
  const step = points.length > 1 ? last.t - points[points.length - 2].t : DAY_MS;

  for (const a of annotations) {
    const t = parseChartDate(a.date);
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
