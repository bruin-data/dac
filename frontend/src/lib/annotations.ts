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

export interface AxisPoint { x: unknown; t: number }

// The chart's distinct x dates in order, or undefined when the x axis isn't all dates.
export function dateAxis(xValues: unknown[]): AxisPoint[] | undefined {
  const byTime = new Map<number, unknown>();
  for (const x of xValues) {
    if (x == null) continue;
    const t = parseChartDate(x);
    if (t === undefined) return undefined;
    if (!byTime.has(t)) byTime.set(t, x);
  }
  if (!byTime.size) return undefined;
  return [...byTime].map(([t, x]) => ({ x, t })).sort((a, b) => a.t - b.t);
}

const isMonthStart = (t: number) => { const d = new Date(t); return d.getUTCDate() === 1 && t % DAY_MS === 0; };
const monthIndex = (t: number) => { const d = new Date(t); return d.getUTCFullYear() * 12 + d.getUTCMonth(); };

// End of the last bucket: month-start axes step by calendar months, others by the smallest gap.
// A lone non-month date can't reveal its bucket size, so it takes every later event.
function axisEnd(points: AxisPoint[]): number {
  const last = points[points.length - 1].t;
  const gaps = points.slice(1).map((p, i) => [p.t, points[i].t]);
  if (points.every((p) => isMonthStart(p.t))) {
    const months = Math.min(...gaps.map(([b, a]) => monthIndex(b) - monthIndex(a)), gaps.length ? Infinity : 1);
    const end = new Date(last);
    end.setUTCMonth(end.getUTCMonth() + months);
    return end.getTime();
  }
  return gaps.length ? last + Math.min(...gaps.map(([b, a]) => b - a)) : Infinity;
}

// Each annotation lands on the latest x at or before its date.
export function placeAnnotations(points: AxisPoint[], annotations: ChartAnnotation[]): Map<string, PlacedAnnotations> {
  const placed = new Map<string, PlacedAnnotations>();
  if (!annotations.length) return placed;
  const end = axisEnd(points);

  for (const a of annotations) {
    const t = parseChartDate(a.date);
    if (t === undefined || t < points[0].t || t >= end) continue;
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
