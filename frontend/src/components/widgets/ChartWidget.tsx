import { useContext, useEffect, useMemo, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent, MouseEvent as ReactMouseEvent, PointerEvent as ReactPointerEvent, ReactNode, RefObject } from "react";
import {
  LineChart, Line, BarChart, Bar, AreaChart, Area, PieChart, Pie, Cell, Sector,
  ScatterChart, Scatter, ZAxis,
  ComposedChart, Sankey,
  Treemap,
  RadarChart, Radar, PolarGrid, PolarAngleAxis, PolarRadiusAxis,
  XAxis, YAxis, CartesianGrid, Tooltip, ResponsiveContainer, Legend, DefaultLegendContent,
  ReferenceLine, ReferenceArea, ErrorBar,
} from "recharts";
import type { TreemapNode } from "recharts";
import type { ColorScale, SliceStyle, Widget, WidgetData } from "../../types/dashboard";
import { axisField, axisFields, buildAxisFormatter, buildTickFormatter, valueField } from "../../lib/format";
import { useTokens } from "../../themes/TemplateProvider";
import { cellColor, resolveScale } from "./conditionalFormat";
import { RowHeightContext } from "../../themes/RowContext";
import { VegaLiteChart } from "./VegaLiteChart";
import { CrossFilterWidgetContext, useCrossFilters } from "../../hooks/useCrossFilter";
import { crossFilterDateRange, previewCrossFilterRows } from "../../lib/crossFilter";
import { dateAxis, placeAnnotations, type PlacedAnnotations } from "../../lib/annotations";
import { ISO_DATE_RE, YEAR_MONTH_RE } from "../../lib/dates";
import { AnnotationPresenceContext, AnnotationsVisibleContext, ChartAnnotationsContext } from "../../hooks/useAnnotations";

const DEFAULT_CHART_HEIGHT = 240;
// Approx pixels consumed by the widget frame's title/padding above the chart.
const FRAME_OVERHEAD = 60;
// Keep auto-sized value axes from consuming the plot on narrow or dual-axis charts.
const MAX_Y_AXIS_TICK_WIDTH = 96;
const MAX_X_AXIS_LABELS = 12;

// Thin labels, never observations. Recharts can hide more on narrow charts.
function sparseXAxisProps(rows: Record<string, unknown>[], key: string | undefined, labelBudget: number, autoDates: boolean) {
  const interval = "preserveEnd" as const;
  if (!key) return { interval };
  const values = rows.map((row) => row[key]);
  const calendar = autoDates ? calendarMonthTicks(values, labelBudget) : undefined;
  if (calendar) return { ticks: calendar, interval };
  if (rows.length <= MAX_X_AXIS_LABELS) return { interval };
  // Named categories keep Recharts' overlap-based thinning so every label that fits stays.
  if (!values.every((value): value is string => typeof value === "string" && (YEAR_MONTH_RE.test(value) || ISO_DATE_RE.test(value)))) return { interval };
  const step = Math.ceil(rows.length / MAX_X_AXIS_LABELS);
  return {
    ticks: values.filter((_, i) => i % step === 0),
    interval,
  };
}

// CI / annotation helpers (mirror the cloud ApexCharts renderer) ───────────
const CI_BAND_OPACITY = 0.18;
const REF_LINE_COLOR = "#6B7280";
const REF_BAND_COLOR = "#F59E0B";
const FOREST_SIG = "#3B82F6";
const FOREST_NOSIG = "#9CA3AF";

// Resolve a yMin/yMax bound (a column name, or a per-series {seriesField: column}
// map) to the bound column for a given series.
function boundColumn(bound: string | Record<string, string> | undefined, field: string): string | undefined {
  if (typeof bound === "string") return bound || undefined;
  if (bound && typeof bound === "object") return bound[field];
  return undefined;
}

// Reference guide lines (refLines) and shaded bands (refBands) as Recharts
// <ReferenceLine>/<ReferenceArea> elements; dropped into any cartesian chart.
// yAxisId binds them to an explicit axis on dual-axis charts (undefined = default).
function renderRefs(widget: Widget, yAxisId?: "left" | "right"): ReactNode[] {
  const els: ReactNode[] = [];
  (widget.refLines ?? []).forEach((l, i) => {
    const pos = l.axis === "y" ? { y: l.value } : { x: l.value };
    els.push(
      <ReferenceLine
        key={`rl-${i}`}
        yAxisId={yAxisId}
        {...pos}
        stroke={l.color ?? REF_LINE_COLOR}
        strokeDasharray="4 4"
        label={l.label ? { value: l.label, position: "insideTopRight", fontSize: 10, fill: REF_LINE_COLOR } : undefined}
      />,
    );
  });
  (widget.refBands ?? []).forEach((b, i) => {
    const pos = b.axis === "y" ? { y1: b.from, y2: b.to } : { x1: b.from, x2: b.to };
    els.push(
      <ReferenceArea
        key={`rb-${i}`}
        yAxisId={yAxisId}
        {...pos}
        fill={b.color ?? REF_BAND_COLOR}
        fillOpacity={0.12}
        stroke={b.color ?? REF_BAND_COLOR}
        strokeOpacity={0.4}
        strokeDasharray="4 4"
        label={b.label ? { value: b.label, position: "insideTop", fontSize: 10, fill: REF_LINE_COLOR } : undefined}
      />,
    );
  });
  return els;
}

interface Props {
  widget: Widget;
  data?: WidgetData;
}

interface ChartSelection {
  select: (row: Record<string, unknown>) => void;
  /** The mark can represent a selection; it stays focusable while a refetch is pending. */
  accepts: (row: Record<string, unknown>, series?: string) => boolean;
  canSelect: (row: Record<string, unknown>, series?: string) => boolean;
  opacity: (row: Record<string, unknown>) => number;
  label: (row: Record<string, unknown>, series?: string) => string;
}

// Custom SVG/HTML charts share the same raw-value, keyboard and highlighting behavior.
function markProps(selection: ChartSelection | undefined, row: Record<string, unknown>) {
  // Marks stay focusable while a refetch is pending, so keyboard focus survives a selection.
  const focusable = selection?.accepts(row);
  const enabled = selection?.canSelect(row);
  return {
    "data-dac-mark": "",
    className: "dac-filter-mark",
    role: focusable ? "button" as const : undefined,
    tabIndex: focusable ? 0 : undefined,
    "aria-disabled": focusable && !enabled ? true : undefined,
    "aria-label": focusable ? selection?.label(row) : undefined,
    style: { cursor: enabled ? "pointer" : undefined, opacity: selection?.opacity(row) ?? 1 },
    onClick: enabled ? () => selection?.select(row) : undefined,
    onKeyDown: focusable ? (event: { key: string; preventDefault: () => void; stopPropagation: () => void }) => {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        event.stopPropagation();
        if (enabled) selection?.select(row);
      }
    } : undefined,
  };
}

function toChartData(data: WidgetData): Record<string, unknown>[] {
  return data.rows.map((row) => {
    const obj: Record<string, unknown> = {};
    data.columns.forEach((col, i) => {
      obj[col.name] = row[i];
    });
    return obj;
  });
}

const MIDNIGHT_RE = /[ T]00:00(?::00(?:\.0+)?)?(?:Z|[+-]\d{2}:?\d{2})?$/;
const MONTHLY_DATE_RE = /^\d{4}-(0[1-9]|1[0-2])(?:-01(?:[T ]00:00(?::00(?:\.0+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?)?$/;

// Monthly tick budget for a chart width; ~75px per "Jan 2015" label.
function monthTickBudget(width: number) {
  return Math.min(MAX_X_AXIS_LABELS, Math.max(2, Math.floor((width || 900) / 75)));
}

const MONTH_TICK_STEPS = [1, 2, 3, 6];

// Ticks sit on actual observations at calendar boundaries: the finest of every
// 1, 2, 3, or 6 months, else Januaries every N years, that fits the budget.
function calendarMonthTicks(values: unknown[], budget: number) {
  if (!values.length || !values.every((value): value is string => typeof value === "string" && MONTHLY_DATE_RE.test(value))) return;
  const months = [...new Set(values)];
  // Single-year labels are short month names; Recharts keeps every one that fits.
  if (new Set(months.map((value) => value.slice(0, 4))).size < 2) return;
  for (const step of MONTH_TICK_STEPS) {
    const ticks = months.filter((value) => (Number(value.slice(5, 7)) - 1) % step === 0);
    if (ticks.length >= 2 && ticks.length <= budget) return ticks;
  }
  const january = months.filter((value) => value.slice(5, 7) === "01");
  const yearStep = Math.ceil(january.length / budget);
  // Try each year offset (2021, 2023 rather than only 2022); complete data then always
  // keeps two or more. Sparse Januaries can still fall short; fall back to month/year labels.
  let ticks: string[] = [];
  for (let offset = 0; offset < yearStep; offset++) {
    const candidate = january.filter((value) => Number(value.slice(0, 4)) % yearStep === offset);
    if (candidate.length > ticks.length && candidate.length <= budget) ticks = candidate;
  }
  return ticks.length >= 2 ? ticks : undefined;
}

// toLocale*String builds a new Intl.DateTimeFormat per call; ticks format often.
const dateFormats = new Map<string, Intl.DateTimeFormat>();
function formatDate(date: Date, options: Intl.DateTimeFormatOptions): string {
  const key = JSON.stringify(options);
  let formatter = dateFormats.get(key);
  if (!formatter) dateFormats.set(key, formatter = new Intl.DateTimeFormat(undefined, options));
  return formatter.format(date);
}

function formatAxisTick(value: unknown, showMidnightTime = false, axis = true): string {
  const s = String(value ?? "");
  const yearMonth = YEAR_MONTH_RE.test(s);
  if (!yearMonth && !ISO_DATE_RE.test(s)) return s;
  const hasTime = !yearMonth && s.length > 10 && (showMidnightTime || !MIDNIGHT_RE.test(s));
  // Date-only categories are local calendar dates; timestamps retain their zone.
  const date = new Date(yearMonth ? `${s}-01T00:00:00` : hasTime ? s.replace(" ", "T") : `${s.slice(0, 10)}T00:00:00`);
  if (isNaN(date.getTime())) return s;
  if (yearMonth) return formatDate(date, { year: "numeric", month: "short" });
  return formatDate(date, {
    ...(!axis && { year: "numeric" }),
    month: "short",
    day: "numeric",
    ...(hasTime && { hour: "2-digit", minute: "2-digit", ...(axis && { hourCycle: "h23" as const }) }),
  });
}

// compactMonths drops the year from monthly ticks (tooltips keep it) for unthinned axes.
function dateAxisLabels(values: unknown[], compactMonths = false) {
  const dates = values.filter((value) => value != null).map(String);
  const monthly = dates.length > 0 && dates.every((value) => MONTHLY_DATE_RE.test(value));
  const multiYear = !compactMonths && new Set(dates.map((value) => value.slice(0, 4))).size > 1;
  const monthLabel = (value: unknown, year: boolean) => MONTHLY_DATE_RE.test(String(value))
    ? formatDate(new Date(`${String(value).slice(0, 7)}-01T00:00:00`), { month: "short", ...(year && { year: "numeric" }) })
    : formatAxisTick(value);
  const showMidnightTime = values.some((value) => {
    const s = String(value ?? "");
    return s.length > 10 && ISO_DATE_RE.test(s) && !MIDNIGHT_RE.test(s);
  });
  return {
    tick: (value: unknown) => monthly ? monthLabel(value, multiYear) : formatAxisTick(value, showMidnightTime),
    tooltip: (value: unknown) => monthly ? monthLabel(value, true) : formatAxisTick(value, showMidnightTime, false),
  };
}

function formatTooltipValue(value: unknown): string {
  const num = Number(value);
  if (!isNaN(num)) return num.toLocaleString();
  return String(value);
}

function formatYTick(value: unknown): string {
  const num = Number(value);
  if (isNaN(num)) return String(value);
  if (Math.abs(num) >= 1_000_000) return `${(num / 1_000_000).toFixed(1)}M`;
  if (Math.abs(num) >= 1_000) return `${(num / 1_000).toFixed(0)}k`;
  return num.toLocaleString();
}

const CHART_COLORS = [
  "chart-1", "chart-2", "chart-3", "chart-4",
  "chart-5", "chart-6", "chart-7", "chart-8",
];

const AXIS_STYLE = { fontSize: 11, fontFamily: '"Geist", system-ui' };

interface TooltipPayloadEntry {
  color?: string;
  fill?: string;
  name?: string;
  dataKey?: string;
  value?: unknown;
}

function CustomTooltip({ active, payload, label, labelFormatter = formatAxisTick, valueFormatter = formatTooltipValue, valueFormatterFor, nameFormatter, annotations }: {
  active?: boolean;
  payload?: TooltipPayloadEntry[];
  label?: unknown;
  labelFormatter?: (val: unknown) => string;
  valueFormatter?: (val: unknown) => string;
  // Per-series formatter keyed by dataKey; used for dual-axis charts so each
  // row formats against its own axis. Falls back to valueFormatter.
  valueFormatterFor?: (dataKey: unknown) => (val: unknown) => string;
  // Maps a payload entry's name for display (e.g. pie slice renames).
  nameFormatter?: (name: unknown) => string;
  annotations?: Map<string, PlacedAnnotations>;
}) {
  const events = annotations?.get(String(label))?.items;
  if (!active || (!payload?.length && !events)) return null;
  return (
    <div data-dac-control className="dac-tooltip">
      <div className="dac-tooltip-label">{labelFormatter(label)}</div>
      {events && (
        <div className="dac-tooltip-annotations">
          {events.map((event, i) => (
            <div key={i} className="dac-tooltip-row">
              <span className="dac-tooltip-annotation" style={{ borderLeftColor: event.color, borderLeftStyle: event.dash && event.dash !== "solid" ? "dashed" : "solid" }} />
              <span className="dac-tooltip-name">{event.label}{event.snapped ? ` · ${formatAxisTick(event.date, false, false)}` : ""}</span>
              {event.category && <span className="dac-tooltip-category">{event.category}</span>}
            </div>
          ))}
        </div>
      )}
      {payload?.map((p, i) => (
        <div key={i} className="dac-tooltip-row">
          <span className="dac-tooltip-dot" style={{ background: p.color ?? p.fill }} />
          <span className="dac-tooltip-name">{nameFormatter ? nameFormatter(p.name) : (p.name ?? p.dataKey)}</span>
          <span className="dac-tooltip-value">{(valueFormatterFor?.(p.dataKey) ?? valueFormatter)(p.value)}</span>
        </div>
      ))}
    </div>
  );
}

// --- Color (long-format) pivot ---

/**
 * Pivot long-format rows (one row per x/category pair) into wide rows
 * (one row per x, one column per category) so Recharts can render one
 * series per category.
 */
function pivotByColor(
  rawData: Record<string, unknown>[],
  xKey: string,
  yKey: string,
  colorKey: string,
): { rows: Record<string, unknown>[]; series: string[] } {
  const series: string[] = [];
  const seen = new Set<string>();
  const byX = new Map<string, Record<string, unknown>>();
  for (const d of rawData) {
    const x = String(d[xKey]);
    const cat = String(d[colorKey]);
    if (!seen.has(cat)) {
      seen.add(cat);
      series.push(cat);
    }
    let row = byX.get(x);
    if (!row) {
      row = { [xKey]: d[xKey] };
      byX.set(x, row);
    }
    row[cat] = d[yKey];
  }
  return { rows: Array.from(byX.values()), series };
}

/** Convert each row's series values to percentages of the row total (0–100). */
function normalizeRows(
  rows: Record<string, unknown>[],
  series: string[],
): Record<string, unknown>[] {
  return rows.map((row) => {
    const total = series.reduce((sum, s) => sum + (Number(row[s]) || 0), 0);
    if (total === 0) return row;
    const out = { ...row };
    for (const s of series) {
      out[s] = ((Number(row[s]) || 0) / total) * 100;
    }
    return out;
  });
}

function formatPercentTick(value: unknown): string {
  const num = Number(value);
  if (isNaN(num)) return String(value);
  return `${Math.round(num)}%`;
}

// --- Histogram data transformation ---

function buildHistogramData(
  rawData: Record<string, unknown>[],
  column: string,
  binCount: number,
  format = (value: number) => value.toFixed(1),
): { bin: string; count: number }[] {
  const values = rawData
    .map((d) => Number(d[column]))
    .filter((v) => !isNaN(v));
  if (values.length === 0) return [];

  const min = Math.min(...values);
  const max = Math.max(...values);
  if (min === max) return [{ bin: String(min), count: values.length }];

  const binWidth = (max - min) / binCount;
  const bins: { bin: string; count: number }[] = [];
  for (let i = 0; i < binCount; i++) {
    const lo = min + i * binWidth;
    const hi = lo + binWidth;
    bins.push({
      bin: `${format(lo)}–${format(hi)}`,
      count: 0,
    });
  }
  for (const v of values) {
    let idx = Math.floor((v - min) / binWidth);
    if (idx >= binCount) idx = binCount - 1;
    bins[idx].count++;
  }
  return bins;
}

// --- Waterfall data transformation ---

function buildWaterfallData(
  rawData: Record<string, unknown>[],
  xKey: string,
  yKey: string,
): { name: string; base: number; value: number; total: number; fill: string; datum: Record<string, unknown> }[] {
  let cumulative = 0;
  return rawData.map((d) => {
    const val = Number(d[yKey]) || 0;
    const base = cumulative;
    cumulative += val;
    return {
      name: String(d[xKey]),
      datum: d,
      base: val >= 0 ? base : cumulative,
      value: Math.abs(val),
      total: cumulative,
      fill: val >= 0 ? "positive" : "negative",
    };
  });
}

// --- Boxplot data transformation ---

function quantile(sorted: number[], q: number): number {
  const pos = (sorted.length - 1) * q;
  const lo = Math.floor(pos);
  const hi = Math.ceil(pos);
  if (lo === hi) return sorted[lo];
  return sorted[lo] + (sorted[hi] - sorted[lo]) * (pos - lo);
}

function buildBoxplotData(
  rawData: Record<string, unknown>[],
  categoryKey: string,
  valueKey: string,
): Record<string, unknown>[] {
  const groups = new Map<string, { category: unknown; values: number[] }>();
  for (const d of rawData) {
    const cat = String(d[categoryKey]);
    const val = Number(d[valueKey]);
    if (isNaN(val)) continue;
    if (!groups.has(cat)) groups.set(cat, { category: d[categoryKey], values: [] });
    groups.get(cat)!.values.push(val);
  }

  return Array.from(groups.entries()).map(([cat, { category, values }]) => {
    values.sort((a, b) => a - b);
    const min = values[0];
    const q1 = quantile(values, 0.25);
    const median = quantile(values, 0.5);
    const q3 = quantile(values, 0.75);
    const max = values[values.length - 1];
    return {
      category: cat,
      datum: { [categoryKey]: category },
      min,
      q1,
      median,
      q3,
      max,
      _q1ToMedian: median - q1,
      _medianToQ3: q3 - median,
    };
  });
}

// --- Sankey data transformation ---

function buildSankeyData(
  rawData: Record<string, unknown>[],
  sourceKey: string,
  targetKey: string,
  valueKey: string,
) {
  const nodes: { name: string; datum: Record<string, unknown> }[] = [];
  const indices = new Map<string, number>();
  const indexFor = (field: string, value: unknown) => {
    const name = String(value);
    let index = indices.get(name);
    if (index === undefined) {
      index = nodes.length;
      indices.set(name, index);
      nodes.push({ name, datum: {} });
    }
    nodes[index].datum[field] = value;
    return index;
  };
  const links = rawData.map((row) => ({
    source: indexFor(sourceKey, row[sourceKey]),
    target: indexFor(targetKey, row[targetKey]),
    value: Number(row[valueKey]) || 0,
    datum: { [sourceKey]: row[sourceKey], [targetKey]: row[targetKey] },
  }));
  // A middle node is both a source and a target. Selecting both would require a self-link,
  // so it selects only its outgoing role.
  for (const node of nodes) {
    if (sourceKey !== targetKey && sourceKey in node.datum) delete node.datum[targetKey];
  }
  return { nodes, links };
}

// --- Calendar heatmap rendering ---

function SvgTooltip({ x, y, lines }: { x: number; y: number; lines: string[] }) {
  const lineH = 16;
  const padX = 8;
  const padY = 6;
  const w = Math.max(...lines.map((l) => l.length * 6.5)) + padX * 2;
  const h = lines.length * lineH + padY * 2;
  return (
    <g data-dac-control style={{ pointerEvents: "none" }}>
      <rect x={x + 8} y={y - h / 2} width={w} height={h} rx={4}
        fill="var(--dac-surface, #fff)" stroke="var(--dac-border, #e5e7eb)" strokeWidth={1} />
      {lines.map((line, i) => (
        <text key={i} x={x + 8 + padX} y={y - h / 2 + padY + (i + 1) * lineH - 4}
          fill="var(--dac-text-primary, #111)" fontSize={11} fontFamily='"Geist", system-ui'>
          {line}
        </text>
      ))}
    </g>
  );
}

function CalendarHeatmap({
  data,
  dateKey,
  valueKey,
  colors,
  axisColor,
  valueFmt,
  selection,
}: {
  data: Record<string, unknown>[];
  dateKey: string;
  valueKey: string;
  colors: string[];
  valueFmt: (val: unknown) => string;
  axisColor: string;
  selection?: ChartSelection;
}) {
  const [hover, setHover] = useState<{ x: number; y: number; date: string; value: number } | null>(null);

  const { weeks, maxVal, months } = useMemo(() => {
    const valueMap = new Map<string, number>();
    const records = new Map<string, Record<string, unknown>>();
    let maxV = 0;
    for (const d of data) {
      const date = String(d[dateKey]).slice(0, 10);
      const val = Number(d[valueKey]) || 0;
      valueMap.set(date, val);
      records.set(date, d);
      if (val > maxV) maxV = val;
    }

    const dates = Array.from(valueMap.keys()).sort();
    if (dates.length === 0) return { weeks: [], maxVal: 0, months: [] };

    const start = new Date(dates[0]);
    const end = new Date(dates[dates.length - 1]);
    start.setDate(start.getDate() - start.getDay());

    const wks: { date: string; value: number; day: number; week: number; datum?: Record<string, unknown> }[] = [];
    const mos: { label: string; week: number }[] = [];
    let weekIdx = 0;
    let lastMonth = -1;
    const cursor = new Date(start);

    while (cursor <= end) {
      const ds = cursor.toISOString().slice(0, 10);
      const month = cursor.getMonth();
      if (month !== lastMonth) {
        const monthNames = ["Jan","Feb","Mar","Apr","May","Jun","Jul","Aug","Sep","Oct","Nov","Dec"];
        mos.push({ label: monthNames[month], week: weekIdx });
        lastMonth = month;
      }
      wks.push({
        date: ds,
        datum: records.get(ds),
        value: valueMap.get(ds) ?? 0,
        day: cursor.getDay(),
        week: weekIdx,
      });
      cursor.setDate(cursor.getDate() + 1);
      if (cursor.getDay() === 0) weekIdx++;
    }

    return { weeks: wks, maxVal: maxV, months: mos };
  }, [data, dateKey, valueKey]);

  if (weeks.length === 0) return null;

  const cellSize = 11;
  const gap = 2;
  const totalWeeks = (weeks[weeks.length - 1]?.week ?? 0) + 1;
  const width = totalWeeks * (cellSize + gap) + 30;
  const height = 7 * (cellSize + gap) + 20;

  const baseColor = colors[0] ?? "#4338CA";

  return (
    <svg className="dac-chart-plot" width="100%" viewBox={`0 0 ${width} ${height}`} style={{ maxHeight: 180 }}
      onMouseLeave={() => setHover(null)}>
      {months.map((m, i) => (
        <text key={i} x={30 + m.week * (cellSize + gap)} y={10} fill={axisColor} fontSize={9} fontFamily='"Geist", system-ui'>
          {m.label}
        </text>
      ))}
      {weeks.map((cell, i) => {
        const intensity = maxVal > 0 ? cell.value / maxVal : 0;
        const opacity = cell.value === 0 ? 0.06 : 0.15 + intensity * 0.85;
        const cx = 30 + cell.week * (cellSize + gap);
        const cy = 16 + cell.day * (cellSize + gap);
        return (
          <rect
            key={i}
            {...markProps(selection, cell.datum ?? {})}
            x={cx}
            y={cy}
            width={cellSize}
            height={cellSize}
            rx={2}
            fill={baseColor}
            fillOpacity={opacity}
            onMouseEnter={() => setHover({ x: cx + cellSize, y: cy + cellSize / 2, date: cell.date, value: cell.value })}
            onMouseLeave={() => setHover(null)}
          />
        );
      })}
      {hover && (
        <SvgTooltip x={hover.x} y={hover.y} lines={[hover.date, valueFmt(hover.value)]} />
      )}
    </svg>
  );
}

// --- Heatmap rendering ---

const HEATMAP_SHADES = [
  { color: "#DBEAFE", name: "Low" },
  { color: "#93C5FD", name: "Medium" },
  { color: "#3B82F6", name: "High" },
  { color: "#1E3A8A", name: "Very High" },
];

// Ink for a value printed on a shaded cell. getTreemapTextColor's 0.32 threshold
// would put white on #3B82F6 (3.7:1) — at 11px the darker ink wins there (5.3:1).
function heatmapCellInk(fill: string): string {
  return (getHexLuminance(fill) ?? 1) > 0.18 ? "#111827" : "#F9FAFB";
}

function HeatmapChart({
  data,
  xKey,
  yKey,
  valueKey,
  xTitle,
  axisColor,
  showValues,
  valueFmt,
  colorScale,
  tokens,
  selection,
}: {
  data: Record<string, unknown>[];
  xKey: string;
  yKey: string;
  valueKey: string;
  xTitle?: string;
  axisColor: string;
  showValues?: boolean;
  valueFmt: (val: unknown) => string;
  colorScale?: ColorScale;
  tokens: Record<string, string>;
  selection?: ChartSelection;
}) {
  const [hover, setHover] = useState<{ x: number; y: number; xLabel: string; yLabel: string; value: number } | null>(null);

  const { cells, records, xLabels, yLabels, minVal, maxVal } = useMemo(() => {
    const xs = [...new Set(data.map((d) => String(d[xKey])))];
    const ys = [...new Set(data.map((d) => String(d[yKey])))];
    let maxV = -Infinity;
    let minV = Infinity;
    const cellMap = new Map<string, number>();
    const recordMap = new Map<string, Record<string, unknown>>();
    for (const d of data) {
      const val = Number(d[valueKey]) || 0;
      const key = JSON.stringify([String(d[xKey]), String(d[yKey])]);
      cellMap.set(key, val);
      recordMap.set(key, d);
      if (val > maxV) maxV = val;
      if (val < minV) minV = val;
    }
    if (!Number.isFinite(minV)) minV = 0;
    if (!Number.isFinite(maxV)) maxV = 1;
    return { cells: cellMap, records: recordMap, xLabels: xs, yLabels: ys, minVal: minV, maxVal: maxV };
  }, [data, xKey, yKey, valueKey]);
  const xDates = useMemo(() => dateAxisLabels(xLabels, true), [xLabels]);

  // Discrete 4-bucket scale (equal-width min→max); a continuous opacity ramp made near-equal values indistinguishable.
  const span = maxVal > minVal ? maxVal - minVal : 1;
  const bucketOf = (v: number) => Math.min(3, Math.max(0, Math.floor(((v - minVal) / span) * 4)));

  // A `colorScale` replaces the buckets with the table gradient's continuous ramp,
  // resolved by the same code — the difference is the domain: every cell in the
  // grid, not one column. Scaled once per data/scale change.
  const scale = useMemo(() => {
    if (!colorScale?.backgroundColor?.length) return null;
    return resolveScale(
      { backgroundColor: colorScale.backgroundColor, range: colorScale.range, unit: colorScale.unit },
      [...cells.values()],
      tokens,
    );
  }, [colorScale, cells, tokens]);

  // Fill + readable ink for one cell, from whichever scale is in play.
  const paint = (v: number): { fill: string; ink: string } => {
    if (scale) {
      const c = cellColor(scale, v);
      if (c) return { fill: c.background, ink: c.text };
    }
    const shade = HEATMAP_SHADES[bucketOf(v)].color;
    return { fill: shade, ink: heatmapCellInk(shade) };
  };

  // Measure width to draw 1:1; a small viewBox scaled to 100% magnified fonts/cells.
  const wrapRef = useRef<HTMLDivElement>(null);
  const [boxW, setBoxW] = useState(720);
  useEffect(() => {
    const el = wrapRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width;
      if (w && w > 0) setBoxW(w);
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // y-labels left, x-ticks + centred x-title below the grid (matches the cloud heatmap).
  const leftPad = 92;
  const rightPad = 16;
  const topPad = 10;
  const cellH = Math.max(28, Math.min(96, 220 / yLabels.length));
  const gridBottom = topPad + yLabels.length * cellH;
  const tickY = gridBottom + 18;
  const titleY = gridBottom + 40;
  const height = gridBottom + (xTitle ? 50 : 26);
  const width = Math.max(240, boxW);
  const gridW = Math.max(48, width - leftPad - rightPad);
  const cellW = gridW / xLabels.length;
  const rectW = Math.max(1, cellW - 4);
  const rectH = Math.max(1, cellH - 4);

  // Cell values, formatted and width-checked once per data/size change — hovering
  // re-renders the whole grid, so this keeps the formatter off that path. A label
  // that would not fit its cell is dropped: the shade carries the magnitude and
  // the tooltip has the exact number.
  const cellLabels = useMemo(() => {
    if (!showValues) return null;
    const fitted = new Map<string, string>();
    for (const [key, val] of cells) {
      const label = valueFmt(val);
      if (truncateTreemapLabel(label, rectW, 11) === label) fitted.set(key, label);
    }
    return fitted;
  }, [cells, showValues, valueFmt, rectW]);

  return (
    <div ref={wrapRef} style={{ width: "100%" }}>
      {scale ? (
        <div data-dac-control style={{ display: "flex", justifyContent: "center", alignItems: "center", gap: 8, marginBottom: 8 }}>
          <span style={{ fontSize: 12, color: axisColor, fontFamily: '"Geist", system-ui' }}>{valueFmt(scale.stops[0].value)}</span>
          <span
            style={{
              width: 160,
              height: 10,
              borderRadius: 2,
              background: `linear-gradient(to right, ${scale.stops.map((st) => `rgb(${st.rgb.join(",")})`).join(", ")})`,
            }}
          />
          <span style={{ fontSize: 12, color: axisColor, fontFamily: '"Geist", system-ui' }}>
            {valueFmt(scale.stops[scale.stops.length - 1].value)}
          </span>
        </div>
      ) : (
      <div data-dac-control style={{ display: "flex", justifyContent: "center", gap: 16, marginBottom: 8, flexWrap: "wrap" }}>
        {HEATMAP_SHADES.map((s) => (
          <div key={s.name} style={{ display: "flex", alignItems: "center", gap: 5 }}>
            <span style={{ width: 12, height: 12, borderRadius: 2, background: s.color, display: "inline-block" }} />
            <span style={{ fontSize: 12, color: axisColor, fontFamily: '"Geist", system-ui' }}>{s.name}</span>
          </div>
        ))}
      </div>
      )}
      <svg className="dac-chart-plot" width="100%" height={height} viewBox={`0 0 ${width} ${height}`}
        onMouseLeave={() => setHover(null)}>
        {yLabels.map((y, j) => (
          <text key={`y-${j}`} x={leftPad - 8} y={topPad + j * cellH + cellH / 2 + 4} fill={axisColor} fontSize={12} fontFamily='"Geist", system-ui' textAnchor="end">
            {String(y)}
          </text>
        ))}
        {xLabels.map((x, i) =>
          yLabels.map((y, j) => {
            const raw = cells.get(JSON.stringify([x, y]));
            const present = raw !== undefined;
            const val = raw ?? 0;
            const fill = present ? paint(val).fill : "#E5E7EB";
            const rx = leftPad + i * cellW + 2;
            const ry = topPad + j * cellH + 2;
            return (
              <rect
                key={`${i}-${j}`}
                {...markProps(selection, records.get(JSON.stringify([x, y])) ?? {})}
                x={rx}
                y={ry}
                width={rectW}
                height={rectH}
                rx={3}
                fill={fill}
                fillOpacity={present ? 1 : 0.4}
                onMouseEnter={() => setHover({ x: rx + cellW, y: ry + cellH / 2, xLabel: x, yLabel: y, value: val })}
                onMouseLeave={() => setHover(null)}
              />
            );
          }),
        )}
        {cellLabels && cellLabels.size > 0 && (
          <g {...AXIS_STYLE} textAnchor="middle" pointerEvents="none">
            {xLabels.map((x, i) =>
              yLabels.map((y, j) => {
                const label = cellLabels.get(JSON.stringify([x, y]));
                if (!label) return null;
                const val = cells.get(JSON.stringify([x, y])) ?? 0;
                return (
                  <text
                    key={`${i}-${j}`}
                    x={leftPad + i * cellW + 2 + rectW / 2}
                    y={topPad + j * cellH + 2 + rectH / 2 + 4}
                    fill={paint(val).ink}
                  >
                    {label}
                  </text>
                );
              }),
            )}
          </g>
        )}
        {xLabels.map((x, i) => (
          <text key={`xt-${i}`} x={leftPad + i * cellW + cellW / 2} y={tickY} fill={axisColor} fontSize={12} fontFamily='"Geist", system-ui' textAnchor="middle">
            {xDates.tick(x)}
          </text>
        ))}
        {xTitle && (
          <text x={leftPad + gridW / 2} y={titleY} fill={axisColor} fontSize={13} fontWeight={600} fontFamily='"Geist", system-ui' textAnchor="middle">
            {xTitle}
          </text>
        )}
        {hover && (
          <SvgTooltip x={hover.x} y={hover.y}
            lines={[`${xDates.tooltip(hover.xLabel)}, ${hover.yLabel}`, valueFmt(hover.value)]} />
        )}
      </svg>
    </div>
  );
}

// --- Dumbbell rendering ---

function DumbbellChart({
  formatterFor,
  data,
  xKey,
  yFields,
  colors,
  axisColor,
  gridColor,
  selection,
}: {
  formatterFor: (field: string) => (val: unknown) => string;
  data: Record<string, unknown>[];
  xKey: string;
  yFields: string[];
  colors: string[];
  axisColor: string;
  gridColor: string;
  selection?: ChartSelection;
}) {
  const startField = yFields[0];
  const endField = yFields[1] ?? yFields[0];

  const { items, maxVal } = useMemo(() => {
    const rows = data.map((d) => ({
      label: String(d[xKey]),
      datum: d,
      start: Number(d[startField]) || 0,
      end: Number(d[endField]) || 0,
    }));
    const maxV = rows.reduce((m, r) => Math.max(m, r.start, r.end), 0);
    return { items: rows, maxVal: maxV };
  }, [data, xKey, startField, endField]);

  const barH = 20;
  const gap = 6;
  const leftPad = 80;
  const rightPad = 16;
  const topPad = 4;
  const chartWidth = 500;
  const height = topPad + items.length * (barH + gap);
  const barWidth = chartWidth - leftPad - rightPad;

  return (
    <svg className="dac-chart-plot" width="100%" viewBox={`0 0 ${chartWidth} ${height}`} style={{ maxHeight: 240 }}>
      {items.map((item, i) => {
        const y = topPad + i * (barH + gap) + barH / 2;
        const x1 = maxVal > 0 ? leftPad + (item.start / maxVal) * barWidth : leftPad;
        const x2 = maxVal > 0 ? leftPad + (item.end / maxVal) * barWidth : leftPad;
        const increasing = item.end >= item.start;
        return (
          <g key={i} {...markProps(selection, item.datum)}>
            <line x1={leftPad} x2={leftPad + barWidth} y1={y} y2={y} stroke={gridColor} strokeOpacity={0.3} />
            <text x={leftPad - 6} y={y + 3} fill={axisColor} fontSize={10} fontFamily='"Geist", system-ui' textAnchor="end">
              {item.label.slice(0, 10)}
            </text>
            <line x1={x1} x2={x2} y1={y} y2={y} stroke={increasing ? colors[0] : colors[3] ?? colors[0]} strokeWidth={2} />
            <circle cx={x1} cy={y} r={4} fill={colors[1] ?? colors[0]}><title>{formatterFor(startField)(item.start)}</title></circle>
            <circle cx={x2} cy={y} r={4} fill={increasing ? colors[0] : colors[3] ?? colors[0]}><title>{formatterFor(endField)(item.end)}</title></circle>
          </g>
        );
      })}
    </svg>
  );
}

// --- Treemap rendering ---

function getHexLuminance(hex: string): number | null {
  const match = hex.match(/^#?([a-f\d]{2})([a-f\d]{2})([a-f\d]{2})$/i);
  if (!match) return null;

  const [, r, g, b] = match;
  const channels = [r, g, b].map((part) => {
    const value = parseInt(part, 16) / 255;
    return value <= 0.03928 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  });

  return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2];
}

function getTreemapTextColor(fill: string): string {
  const luminance = getHexLuminance(fill);
  if (luminance === null) return "var(--dac-text-primary)";
  return luminance > 0.32 ? "#0A0D14" : "#FFFFFF";
}

function truncateTreemapLabel(label: string, width: number, fontSize: number): string {
  const maxChars = Math.floor((width - 16) / (fontSize * 0.58));
  if (maxChars <= 1) return "";
  if (label.length <= maxChars) return label;
  return `${label.slice(0, Math.max(1, maxChars - 3))}...`;
}

function TreemapCell({ selection, ...node }: TreemapNode & { selection?: ChartSelection }) {
  const fill = typeof node.fill === "string" ? node.fill : "var(--dac-accent)";
  const textColor = getTreemapTextColor(fill);
  const canShowLabel = node.width >= 42 && node.height >= 24;
  const fontSize = node.width >= 150 && node.height >= 56 ? 12 : 11;
  const label = canShowLabel ? truncateTreemapLabel(node.name, node.width, fontSize) : "";

  return (
    <g {...markProps(selection, !node.children && node.datum && typeof node.datum === "object" ? node.datum as Record<string, unknown> : {})}>
      <rect
        x={node.x}
        y={node.y}
        width={node.width}
        height={node.height}
        fill={fill}
        stroke="var(--dac-surface)"
        strokeWidth={1}
      />
      {label && (
        <text
          x={node.x + 8}
          y={node.y + 16}
          fill={textColor}
          stroke="none"
          fontFamily='"Geist", system-ui'
          fontSize={fontSize}
          fontWeight={500}
          dominantBaseline="middle"
          opacity={0.92}
          style={{ pointerEvents: "none" }}
        >
          {label}
        </text>
      )}
    </g>
  );
}

// --- Gauge rendering ---

function GaugeChart({
  current,
  target,
  colors,
  axisColor,
  gridColor,
  valueFmt,
}: {
  current: number;
  target: number;
  colors: string[];
  valueFmt: (val: unknown) => string;
  axisColor: string;
  gridColor: string;
}) {
  const safeTarget = target > 0 ? target : 1;
  const ratio = Math.max(0, Math.min(1, current / safeTarget));

  const width = 240;
  const height = 150;
  const cx = width / 2;
  const cy = height - 16;
  const r = 90;
  const stroke = 14;

  // Semi-circle from 180° (left) to 0° (right)
  const polarToCart = (deg: number) => {
    const rad = (deg * Math.PI) / 180;
    return { x: cx + r * Math.cos(rad), y: cy - r * Math.sin(rad) };
  };

  const bgPath = (() => {
    const a = polarToCart(180);
    const b = polarToCart(0);
    return `M ${a.x} ${a.y} A ${r} ${r} 0 0 1 ${b.x} ${b.y}`;
  })();

  const fgPath = (() => {
    const endDeg = 180 - ratio * 180;
    const a = polarToCart(180);
    const b = polarToCart(endDeg);
    return `M ${a.x} ${a.y} A ${r} ${r} 0 0 1 ${b.x} ${b.y}`;
  })();

  const pct = Math.round(ratio * 100);

  return (
    <svg width="100%" viewBox={`0 0 ${width} ${height}`} style={{ maxHeight: 240 }}>
      <path d={bgPath} stroke={gridColor} strokeWidth={stroke} strokeLinecap="round" fill="none" opacity={0.4} />
      {ratio > 0 && (
        <path d={fgPath} stroke={colors[0]} strokeWidth={stroke} strokeLinecap="round" fill="none" />
      )}
      <text x={cx} y={cy - 18} textAnchor="middle"
        fill="var(--dac-text-primary)" fontSize={26} fontWeight={600} fontFamily='"Geist", system-ui'>
        {valueFmt(current)}
      </text>
      <text x={cx} y={cy + 2} textAnchor="middle"
        fill={axisColor} fontSize={11} fontFamily='"Geist", system-ui'>
        {pct}% of {valueFmt(safeTarget)}
      </text>
    </svg>
  );
}

// --- Candlestick rendering ---

function CandlestickChart({
  data,
  xKey,
  openKey,
  highKey,
  lowKey,
  closeKey,
  colors,
  axisColor,
  gridColor,
  valueFmt,
  tickFmt,
  selection,
}: {
  data: Record<string, unknown>[];
  xKey: string;
  openKey: string;
  highKey: string;
  lowKey: string;
  closeKey: string;
  colors: string[];
  valueFmt: (val: unknown) => string;
  tickFmt: (val: unknown) => string;
  axisColor: string;
  gridColor: string;
  selection?: ChartSelection;
}) {
  const [hover, setHover] = useState<{
    x: number; y: number; label: string;
    open: number; high: number; low: number; close: number;
  } | null>(null);

  const items = useMemo(() => data.map((d) => ({
    label: String(d[xKey]),
    datum: d,
    open: Number(d[openKey]) || 0,
    high: Number(d[highKey]) || 0,
    low: Number(d[lowKey]) || 0,
    close: Number(d[closeKey]) || 0,
  })), [data, xKey, openKey, highKey, lowKey, closeKey]);
  const xDates = useMemo(() => dateAxisLabels(items.map((item) => item.label)), [items]);

  if (items.length === 0) return null;

  const allVals = items.flatMap((i) => [i.high, i.low, i.open, i.close]);
  const dataMin = Math.min(...allVals);
  const dataMax = Math.max(...allVals);
  const pad = (dataMax - dataMin) * 0.05 || 1;
  const yMin = dataMin - pad;
  const yMax = dataMax + pad;

  const width = 600;
  const height = 240;
  const padL = 44;
  const padR = 8;
  const padT = 8;
  const padB = 28;
  const plotW = width - padL - padR;
  const plotH = height - padT - padB;

  const yToPx = (v: number) => padT + plotH - ((v - yMin) / (yMax - yMin)) * plotH;
  const step = plotW / items.length;
  const bodyW = Math.max(2, Math.min(16, step * 0.6));

  const upColor = colors[0];
  const downColor = colors[3] ?? "#DC2626";

  const tickCount = 4;
  const yTicks = Array.from({ length: tickCount + 1 }, (_, i) => yMin + (i / tickCount) * (yMax - yMin));

  const labelStride = Math.max(1, Math.ceil(items.length / 8));

  return (
    <svg className="dac-chart-plot" width="100%" viewBox={`0 0 ${width} ${height}`} style={{ maxHeight: 240 }}
      onMouseLeave={() => setHover(null)}>
      {yTicks.map((v, i) => {
        const y = yToPx(v);
        return (
          <g key={i}>
            <line x1={padL} x2={width - padR} y1={y} y2={y}
              stroke={gridColor} strokeOpacity={0.5} strokeDasharray="3 3" />
            <text x={padL - 6} y={y + 3} textAnchor="end"
              fill={axisColor} fontSize={11} fontFamily='"Geist", system-ui'>
              {tickFmt(v)}
            </text>
          </g>
        );
      })}
      {items.map((item, i) => {
        const cx = padL + i * step + step / 2;
        const yH = yToPx(item.high);
        const yL = yToPx(item.low);
        const yO = yToPx(item.open);
        const yC = yToPx(item.close);
        const up = item.close >= item.open;
        const color = up ? upColor : downColor;
        const top = Math.min(yO, yC);
        const h = Math.max(1, Math.abs(yC - yO));
        return (
          <g key={i} {...markProps(selection, item.datum)}
            onMouseEnter={() => setHover({ x: cx, y: (yH + yL) / 2, ...item })}
            onMouseLeave={() => setHover(null)}>
            <line x1={cx} x2={cx} y1={yH} y2={yL} stroke={color} strokeWidth={1} />
            <rect x={cx - bodyW / 2} y={top} width={bodyW} height={h}
              fill={color} stroke={color} />
            {i % labelStride === 0 && (
              <text x={cx} y={height - padB + 14} textAnchor="middle"
                fill={axisColor} fontSize={10} fontFamily='"Geist", system-ui'>
                {xDates.tick(item.label)}
              </text>
            )}
          </g>
        );
      })}
      {hover && (
        <SvgTooltip x={hover.x + bodyW / 2} y={hover.y}
          lines={[
            xDates.tooltip(hover.label),
            `O ${valueFmt(hover.open)}  H ${valueFmt(hover.high)}`,
            `L ${valueFmt(hover.low)}  C ${valueFmt(hover.close)}`,
          ]} />
      )}
    </svg>
  );
}

// --- Funnel rendering ---

/**
 * A conversion funnel: one centered, tapering bar per stage. Unlike a plain
 * funnel chart, this surfaces the two numbers that matter for an onboarding
 * funnel — each stage's share of the top of the funnel (overall conversion)
 * and the step-to-step conversion between consecutive stages (drop-off).
 *
 * Rows are taken in the order the query returns them (top of funnel first);
 * no sorting is applied so stages stay in their intended sequence.
 *
 * Orientation follows the widget's `horizontal` flag: the default stacks
 * stages top-to-bottom (bars taper by width); `horizontal: true` lays them
 * left-to-right (bars taper by height, like a column funnel).
 */
function FunnelChart({
  data,
  labelKey,
  valueKey,
  colors,
  slices,
  tokens,
  height,
  horizontal = false,
  valueFmt,
  selection,
}: {
  data: Record<string, unknown>[];
  labelKey: string;
  valueKey: string;
  colors: string[];
  slices?: Record<string, SliceStyle>;
  tokens: Record<string, string>;
  height: number;
  horizontal?: boolean;
  valueFmt: (val: unknown) => string;
  selection?: ChartSelection;
}) {
  const raw = data
    .map((d) => ({ datum: d, label: String(d[labelKey] ?? ""), value: Number(d[valueKey]) || 0 }))
    .filter((s) => s.label !== "");

  if (raw.length === 0) {
    return <div className="text-[var(--dac-text-muted)] text-xs py-6 text-center">No data</div>;
  }

  const topValue = raw[0].value || 1;
  const maxValue = Math.max(...raw.map((s) => s.value)) || 1;
  const textPrimary = tokens["text-primary"] || "#0A0D14";
  const textMuted = tokens["text-muted"] || "#868C98";
  const barColor = colors[0] || "#4338CA";

  // Per-stage derived numbers, shared by both orientations. `extent` is the
  // bar's share of the largest stage (width when vertical, height when
  // horizontal); a floor keeps thin stages readable.
  const stages = raw.map((s, i) => ({
    ...s,
    extent: Math.max(8, (s.value / maxValue) * 100),
    pctOfTop: topValue > 0 ? (s.value / topValue) * 100 : 0,
    stepConv: i === 0 ? null : raw[i - 1].value > 0 ? (s.value / raw[i - 1].value) * 100 : 0,
    // Fade successive stages so depth reads without extra chrome.
    opacity: 1 - (i / Math.max(raw.length, 1)) * 0.55,
    // Per-stage slices[label] override, else the single funnel colour.
    color: slices?.[s.label]?.color || barColor,
    // Renamed display name, else the raw label.
    name: slices?.[s.label]?.label?.trim() || s.label,
  }));

  if (horizontal) {
    return (
      <div className="dac-chart-plot flex items-stretch overflow-x-auto px-1" style={{ height }}>
        {stages.map((s, i) => (
          <div key={i} className="flex min-w-0 flex-1 items-stretch">
            {i > 0 && s.stepConv !== null && (
              <div
                className="flex shrink-0 flex-col items-center justify-center px-0.5 text-[10px] font-medium leading-tight tabular-nums"
                style={{ color: textMuted }}
                title={`${s.stepConv.toFixed(1)}% of the previous stage continued`}
              >
                <span aria-hidden>→</span>
                <span>{s.stepConv.toFixed(1)}%</span>
              </div>
            )}
            <div className="flex min-w-0 flex-1 flex-col items-center">
              <span
                className="w-full truncate text-center text-[11px] font-medium leading-tight"
                style={{ color: textPrimary }}
                title={s.name}
              >
                {s.name}
              </span>
              <div className="flex w-full flex-1 items-center justify-center py-1">
                <div
                  {...markProps(selection, s.datum)}
                  className="dac-filter-mark flex w-[72%] items-center justify-center rounded-[3px]"
                  style={{ height: `${s.extent}%`, background: s.color, opacity: s.opacity * (selection?.opacity(s.datum) ?? 1), cursor: selection?.canSelect(s.datum) ? "pointer" : undefined }}
                >
                  <span
                    className="px-1 text-[11px] font-semibold tabular-nums text-white"
                    style={{ textShadow: "0 1px 2px rgba(0,0,0,0.25)" }}
                  >
                    {valueFmt(s.value)}
                  </span>
                </div>
              </div>
              <span className="text-[10px] tabular-nums leading-tight" style={{ color: textMuted }}>
                {Math.round(s.pctOfTop)}%
              </span>
            </div>
          </div>
        ))}
      </div>
    );
  }

  return (
    <div className="dac-chart-plot flex flex-col overflow-y-auto px-1" style={{ height }}>
      {/* my-auto centers the stages when they fit; when they exceed the height
          the container scrolls instead of clipping later stages. */}
      <div className="my-auto flex flex-col gap-0.5">
        {stages.map((s, i) => (
        <div key={i} className="flex flex-col items-center">
          {i > 0 && s.stepConv !== null && (
            <div
              className="flex items-center gap-1 py-[3px] text-[10px] font-medium tabular-nums"
              style={{ color: textMuted }}
              title={`${s.stepConv.toFixed(1)}% of the previous stage continued`}
            >
              <span aria-hidden>↓</span>
              <span>{s.stepConv.toFixed(1)}%</span>
            </div>
          )}
          <div className="flex w-full items-baseline justify-between gap-2 leading-none">
            <span
              className="truncate text-[11px] font-medium"
              style={{ color: textPrimary }}
              title={s.name}
            >
              {s.name}
            </span>
            <span className="shrink-0 text-[10px] tabular-nums" style={{ color: textMuted }}>
              {Math.round(s.pctOfTop)}%
            </span>
          </div>
          <div className="mt-1 flex w-full justify-center">
            <div
              {...markProps(selection, s.datum)}
              className="dac-filter-mark flex h-7 items-center justify-center rounded-[3px]"
              style={{ width: `${s.extent}%`, background: s.color, opacity: s.opacity * (selection?.opacity(s.datum) ?? 1), cursor: selection?.canSelect(s.datum) ? "pointer" : undefined }}
            >
              <span
                className="px-2 text-[11px] font-semibold tabular-nums text-white"
                style={{ textShadow: "0 1px 2px rgba(0,0,0,0.25)" }}
              >
                {valueFmt(s.value)}
              </span>
            </div>
          </div>
        </div>
        ))}
      </div>
    </div>
  );
}

// --- Main chart component ---

// Height consumed by the y-axis title line rendered above the plot.
const Y_TITLE_OFFSET = 18;

export function ChartWidget({ widget, data }: Props) {
  const tokens = useTokens();
  // Where the current press began, so a drag released over a point does not select it.
  const press = useRef<{ x: number; y: number } | null>(null);
  if (widget.chart === "vega-lite") {
    return <VegaLiteChart widget={widget} data={data} />;
  }
  const plotEvents = {
    onPointerDownCapture: (event: ReactPointerEvent) => {
      press.current = event.button === 0 ? { x: event.clientX, y: event.clientY } : null;
    },
    onPointerUp: () => { press.current = null; },
  };
  const yTitle = widget.y?.title;
  if (!yTitle) {
    return <div data-dac-plot {...plotEvents}><ChartBody widget={widget} data={data} press={press} /></div>;
  }
  // Like cloud: the y-axis title sits under the widget title, not rotated
  // alongside the axis.
  return (
    <div data-dac-plot {...plotEvents}>
      <div data-dac-control style={{ ...AXIS_STYLE, color: tokens["text-muted"], marginBottom: 4 }}>{yTitle}</div>
      <ChartBody widget={widget} data={data} press={press} titleOffset={Y_TITLE_OFFSET} />
    </div>
  );
}

const NO_ANNOTATIONS = new Map<string, PlacedAnnotations>();

// Hidden lines still count, so the dashboard keeps its toggle to show them again.
function useReportAnnotations(draws: boolean) {
  const report = useContext(AnnotationPresenceContext);
  const widgetId = useContext(CrossFilterWidgetContext);
  useEffect(() => {
    if (!report || !widgetId || !draws) return;
    report(widgetId, true);
    return () => report(widgetId, false);
  }, [report, widgetId, draws]);
}

function ChartBody({ widget, data, press, titleOffset = 0 }: Props & { press: RefObject<{ x: number; y: number } | null>; titleOffset?: number }) {
  const interactions = useCrossFilters(widget, data);
  const { items: annotations, failed: failedAnnotations } = useContext(ChartAnnotationsContext);
  const annotationsVisible = useContext(AnnotationsVisibleContext);
  const pointDates = ["calendar", "candlestick", "sparkline", "xmr"].includes(widget.chart ?? "");
  const interaction = interactions.some((binding) => binding.filter.type !== "date-range" || pointDates);
  const dateBinding = interactions.find((binding) => binding.filter.type === "date-range");
  const rangeDrag = useRef<{ from: string; to: string; x: number; data: typeof data } | null>(null);
  const [rangePreview, setRangePreview] = useState<{ from: string; to: string } | null>(null);
  const [labelBudget, setLabelBudget] = useState(() => monthTickBudget(0));
  const tokens = useTokens();
  const rowHeight = useContext(RowHeightContext);
  const chartHeight = (rowHeight !== undefined
    ? Math.max(80, rowHeight - FRAME_OVERHEAD)
    : DEFAULT_CHART_HEIGHT) - titleOffset;

  const pending = interactions.some((binding) => !binding.ready);
  const sourceData = data?.rows?.length ? toChartData(data) : [];
  // Narrow clicked categories immediately, without a faded copy of the old chart.
  // If the old aggregates cannot represent this selection, wait for fresh data.
  const chartData = previewCrossFilterRows(sourceData, interactions);
  const xKey = axisField(widget.x);
  // Charts without annotation sources skip parsing their x values.
  const axis = xKey && (annotations.length || failedAnnotations.length) ? dateAxis(chartData.map((row) => row[xKey])) : undefined;
  const placedAnnotations = axis ? placeAnnotations(axis, annotations) : NO_ANNOTATIONS;
  useReportAnnotations(placedAnnotations.size > 0);
  const shownAnnotations = annotationsVisible ? placedAnnotations : NO_ANNOTATIONS;
  const annotationWarning = annotationsVisible && axis && failedAnnotations.length && widget.horizontal !== true
    ? `Annotations failed to load: ${failedAnnotations.map((f) => `${f.name} (${f.error})`).join("; ")}`
    : undefined;
  if (!chartData.length) {
    return <div className="flex items-center justify-center text-[var(--dac-text-muted)] text-xs"
      style={{ height: chartHeight }} role={pending ? "status" : undefined}>{pending ? "Loading…" : "No data"}</div>;
  }
  // Color pivots key series by String(value); keep the raw value so a null
  // series stays unselectable instead of becoming the literal "null".
  const colorField = ["bar", "line", "area"].includes(widget.chart ?? "") ? widget.color?.field : undefined;
  const colorValues = new Map<string, unknown>();
  if (interaction && colorField) {
    for (const d of chartData) {
      const key = String(d[colorField]);
      if (!colorValues.has(key)) colorValues.set(key, d[colorField]);
    }
  }
  const colors = CHART_COLORS.map((key) => tokens[key] || "#888");
  const gridColor = tokens["border"];
  const axisColor = tokens["text-muted"];

  // Right value axis: a y-column plots against it when listed in widget.y2.field.
  // hasDual gates every branch so single-axis charts render exactly as before.
  const y2Keys = axisFields(widget.y2);
  const hasDual = y2Keys.length > 0;
  const rightSet = new Set(y2Keys);
  const allYKeys = [...axisFields(widget.y), ...y2Keys];
  // undefined yAxisId = Recharts' default axis, so non-dual charts pass no id.
  const axisIdFor = (field: string): "left" | "right" | undefined =>
    hasDual ? (rightSet.has(field) ? "right" : "left") : undefined;

  // Per-series line styling: grouped under widget.series ({col:{color,curve,dash}}),
  // each falling back to the chart-wide curve/dash. Overrides key by y-column, so
  // pass `own=false` in color-pivot mode where series are values, not columns.
  const curveType = (v?: string): "linear" | "stepAfter" | "monotone" =>
    v === "straight" ? "linear" : v === "stepline" ? "stepAfter" : "monotone";
  const DASH_ARRAY: Record<string, string> = { dotted: "1 5", dashed: "6 4", "long-dash": "12 6" };
  const dashArrayFor = (v?: string): string | undefined => (v && v !== "solid" ? DASH_ARRAY[v] : undefined);
  const styleOf = (field: string) => widget.series?.[field] ?? {};
  // Right-axis series inherit their chart-wide curve/dash from y2, not y.
  const axisOf = (field: string) => (rightSet.has(field) ? widget.y2 : widget.y);
  const seriesCurve = (field: string, own: boolean) => curveType(own ? (styleOf(field).curve ?? axisOf(field)?.curve) : widget.y?.curve);
  const seriesDash = (field: string, own: boolean) => dashArrayFor(own ? (styleOf(field).dash ?? axisOf(field)?.dash) : widget.y?.dash);
  const seriesColor = (field: string, i: number, own: boolean) => (own && styleOf(field).color) || colors[i % colors.length];
  // Per-slice colour for label/value charts (pie/treemap/funnel), keyed by the
  // slice's data label; falls back to the palette by position.
  const sliceColor = (label: unknown, i: number) => widget.slices?.[String(label ?? "")]?.color || colors[i % colors.length];
  // Display name for a slice: the slices[label].label rename, else the raw label.
  const sliceLabel = (label: unknown) => widget.slices?.[String(label ?? "")]?.label?.trim() || String(label ?? "");
  const yDomain: [number, string] | undefined = widget.y?.beginAtZero ? [0, "auto"] : undefined;
  // Point markers: shown on sparse line/area series by default, hidden when
  // y.markers is false (dense series stay dotless to avoid clutter).
  const showMarkers = widget.y?.markers !== false;
  const passiveDot = { r: 4, "data-dac-mark": "" };
  const lineActiveDot = { r: 3, strokeWidth: 0, "data-dac-mark": "" };
  // Recharts fills a Line's dots white; with no stroke they'd vanish on a light background, so they take the series color.
  const dotFor = (n: number, fill?: string) => (showMarkers && n <= 30 ? { r: 2, strokeWidth: 0, ...(fill && { fill }), "data-dac-mark": "" } : false);

  const yKeys = axisFields(widget.y);
  // A heatmap's y is a category dimension, never the cell value.
  const valueKey = valueField(widget.value) || (widget.chart === "heatmap" ? undefined : yKeys[0]) || widget.metrics?.[0] || widget.metric || "value";
  const valueFmt = buildAxisFormatter(widget.value ?? { field: valueKey }, formatTooltipValue);
  const dateLabels = dateAxisLabels(chartData.map((row) => row[xKey ?? ""]));
  const xTick = buildAxisFormatter(widget.x, dateLabels.tick);
  const xTooltip = buildAxisFormatter(widget.x, dateLabels.tooltip);
  // Numeric x ticks (scatter, bubble) stay compact.
  const xNumberTick = buildTickFormatter(widget.x, formatAxisTick);
  const yTick = buildTickFormatter(widget.y, formatYTick);
  const yTooltipValue = buildAxisFormatter(widget.y, formatTooltipValue);
  // The title renders at the bottom edge of a taller x-axis band so it never
  // collides with a legend rendered below the plot.
  const xLabelProps = widget.x?.title
    ? {
        label: { value: widget.x.title, position: "insideBottom" as const, offset: 0, style: { ...AXIS_STYLE, fill: axisColor } },
        height: 44,
      }
    : {};

  const commonAxisProps = {
    tick: { ...AXIS_STYLE, fill: axisColor },
    axisLine: false,
    tickLine: false,
  };
  // Formatted values can be wider than Recharts' fixed 60px default. Measure
  // Y axes from their rendered ticks so leading characters stay visible, but
  // truncate exceptionally long labels before they consume the plot area.
  const autoWidthYAxisProps = {
    ...commonAxisProps,
    tick: { ...commonAxisProps.tick, width: MAX_Y_AXIS_TICK_WIDTH, maxLines: 1, breakAll: true },
    width: "auto" as const,
  };

  const y2Tick = buildTickFormatter(widget.y2, formatYTick);
  const y2Domain: [number, string] | undefined = widget.y2?.beginAtZero ? [0, "auto"] : undefined;
  const leftAxisId = hasDual ? "left" : undefined;
  // Each tooltip row formats against its owning axis, so a right-axis % value
  // never borrows the left axis' $ format. A bubble's size has no axis format.
  const valueFormatterFor = (dataKey: unknown) => widget.color?.field ? yTooltipValue : widget.size && dataKey === widget.size ? formatTooltipValue : buildAxisFormatter(
    dataKey === xKey ? widget.x : (axisOf(String(dataKey)) ?? widget.value), formatTooltipValue, String(dataKey),
  );
  const rightYAxis = hasDual ? (
    <YAxis
      yAxisId="right"
      orientation="right"
      {...autoWidthYAxisProps}
      dx={4}
      tickFormatter={y2Tick}
      domain={y2Domain}
      {...(widget.y2?.title
        ? { label: { value: widget.y2.title, angle: 90, position: "insideRight" as const, style: { ...AXIS_STYLE, fill: axisColor } } }
        : {})}
    />
  ) : null;

  // Color charts pivot rows into series. Recover the category from the series
  // key; all other chart selections use the original, unformatted result value.
  const bindingValue = (binding: (typeof interactions)[number], row: Record<string, unknown>, series?: string) =>
    colorField === binding.field ? colorValues.get(series ?? "") : row[binding.field];
  const selectRow = (row: Record<string, unknown>, series?: string) => {
    if (pointDates) {
      for (const binding of interactions.filter((binding) => binding.filter.type === "date-range")) {
        binding.selectRange(row[binding.field], row[binding.field]);
      }
    }
    const seen = new Set<string>();
    const selections = interactions.map((binding) => ({
      binding,
      value: bindingValue(binding, row, series),
    })).filter(({ binding, value }) => {
      if (seen.has(binding.filter.name) || !binding.canSelect(value)) return false;
      seen.add(binding.filter.name);
      return true;
    });
    // A different series at the same x keeps the shared x selection. Toggle
    // everything off only when this exact combination is already selected.
    const selected = selections.every(({ binding, value }) => binding.isSelected(value));
    for (const { binding, value } of selections) {
      if (selected || !binding.isSelected(value)) binding.select(value);
    }
  };
  const sourceSelections = interactions.filter((binding) => binding.isSource && binding.active && binding.filter.type !== "date-range");
  const selectionOpacity = (row: Record<string, unknown>, series?: string) =>
    sourceSelections.filter((binding) => binding.field === colorField || Object.prototype.hasOwnProperty.call(row, binding.field))
      .every((binding) => binding.isSelected(bindingValue(binding, row, series))) ? 1 : 0.35;
  const seriesOpacity = (series: string) => sourceSelections
    .filter((binding) => binding.field === colorField)
    .every((binding) => binding.isSelected(colorValues.get(series))) ? 1 : 0.35;
  const markStyle = interactions.some((binding) => binding.ready && binding.filter.type !== "date-range") ? { cursor: "pointer" } : undefined;
  // Bind to the actual point. Recharts can replace a regular dot with an
  // active dot between pointer-down and pointer-up, so the up event is more
  // reliable than a click (whose target becomes the enclosing SVG).
  // `ownFill` ignores the parent mark's fill: Lines default to white and Radars to a translucent fill.
  const selectableDot = (series: string, radius: number, color: string, ownFill = false) => (dot: {
    cx?: number; cy?: number; fill?: string; fillOpacity?: number | string; stroke?: string; payload?: Record<string, unknown>;
  }) => {
    // Gaps in a color split have no y; Recharts' default Dot skips them too.
    if (!Number.isFinite(dot.cx) || !Number.isFinite(dot.cy)) return <g />;
    return <circle data-dac-mark className="recharts-dot dac-filter-point" cx={dot.cx} cy={dot.cy}
      r={radius} fill={ownFill ? color : dot.fill ?? color} fillOpacity={ownFill ? 1 : dot.fillOpacity} strokeWidth={0}
      style={dot.payload && selection.canSelect(dot.payload, series) ? { cursor: "pointer" } : undefined}
      opacity={dot.payload ? selectionOpacity(dot.payload, series) : 1}
      role={dot.payload && selection.accepts(dot.payload, series) ? "button" : undefined}
      tabIndex={dot.payload && selection.accepts(dot.payload, series) ? 0 : undefined}
      aria-disabled={dot.payload && selection.accepts(dot.payload, series) && !selection.canSelect(dot.payload, series) ? true : undefined}
      aria-label={dot.payload ? selection.label(dot.payload, series) : undefined}
      onKeyDown={(event) => {
        if (dot.payload && (event.key === "Enter" || event.key === " ")) {
          event.preventDefault();
          // Recharts' accessibility layer also toggles its keyboard tooltip on Enter.
          event.stopPropagation();
          selectRow(dot.payload, series);
        }
      }}
      onPointerUp={(event) => {
        event.stopPropagation();
        const start = press.current;
        press.current = null;
        // Only a press released in place selects; drags, including date-range drags, do not.
        if (!start || Math.hypot(event.clientX - start.x, event.clientY - start.y) >= 4) return;
        if (event.button === 0 && dot.payload) selectRow(dot.payload, series);
      }} />;
  };

  const markSelectable = (row: Record<string, unknown>, series: string | undefined, whenReady: boolean) =>
    interactions.some((binding) => (!whenReady || binding.ready) && (binding.filter.type === "date-range"
      ? pointDates && !!crossFilterDateRange(row[binding.field], row[binding.field])
      : binding.accepts(bindingValue(binding, row, series))));
  const selection: ChartSelection = {
    select: selectRow,
    opacity: selectionOpacity,
    label: (row, series) => interactions.filter((binding) => bindingValue(binding, row, series) != null)
      .map((binding) => `${binding.field}: ${String(bindingValue(binding, row, series))}`).join(", "),
    accepts: (row, series) => markSelectable(row, series, false),
    canSelect: (row, series) => markSelectable(row, series, true),
  };
  // Recharts gives bars, slices and symbols no keyboard handling. Cell and shape props reach the rendered mark.
  const keyboardMark = (row: Record<string, unknown>, series?: string) => !selection.accepts(row, series) ? {} : {
    role: "button" as const,
    tabIndex: 0,
    "aria-disabled": selection.canSelect(row, series) ? undefined : true,
    "aria-label": selection.label(row, series),
    onKeyDown: (event: ReactKeyboardEvent) => {
      if (event.key !== "Enter" && event.key !== " ") return;
      event.preventDefault();
      // Recharts' accessibility layer also toggles its keyboard tooltip on Enter.
      event.stopPropagation();
      selectRow(row, series);
    },
  };

  const cancelRange = () => {
    rangeDrag.current = null;
    setRangePreview(null);
  };
  const rangeEvents = dateBinding?.ready ? {
    style: { userSelect: "none" as const, cursor: "crosshair" },
    onMouseDown: (state: { activeLabel?: string | number; isTooltipActive: boolean }, event: ReactMouseEvent) => {
      if (event.button !== 0 || !state.isTooltipActive || !crossFilterDateRange(state.activeLabel, state.activeLabel)) return;
      const from = String(state.activeLabel);
      rangeDrag.current = { from, to: from, x: event.clientX, data };
      setRangePreview({ from, to: from });
    },
    onMouseMove: (state: { activeLabel?: string | number; isTooltipActive: boolean }) => {
      const drag = rangeDrag.current;
      if (!drag || !state.isTooltipActive || !crossFilterDateRange(state.activeLabel, state.activeLabel)) return;
      const to = String(state.activeLabel);
      if (drag.to !== to) {
        drag.to = to;
        setRangePreview({ from: drag.from, to });
      }
    },
    onMouseUp: (state: { activeLabel?: string | number; isTooltipActive: boolean }, event: ReactMouseEvent) => {
      const drag = rangeDrag.current;
      cancelRange();
      if (event.button !== 0 || !drag || drag.data !== data || !state.isTooltipActive || Math.abs(event.clientX - drag.x) < 4) return;
      dateBinding.selectRange(drag.from, state.activeLabel ?? drag.to, sourceData.map((row) => row[dateBinding.field]));
    },
    // Releasing outside the chart must not leave a pending selection behind.
    onMouseLeave: cancelRange,
  } : {};
  const rangeHighlight = dateBinding?.ready && rangePreview ? (
    <ReferenceArea x1={rangePreview.from} x2={rangePreview.to} yAxisId={leftAxisId}
      fill="var(--dac-accent)" fillOpacity={0.12} stroke="none" pointerEvents="none" />
  ) : null;

  const cartesianMargin = { top: 4, right: hasDual ? 12 : 8, bottom: 4, left: 4 };
  const gridProps = { vertical: false, stroke: gridColor, strokeOpacity: 0.5, strokeDasharray: "3 3" };
  const annotationLines = (yAxisId?: "left" | "right") => [...shownAnnotations.values()].flatMap(({ x, items }) =>
    items.map((event, i) => (
      <ReferenceLine key={`annotation-${String(x)}-${i}`} x={x as string} yAxisId={yAxisId}
        stroke={event.color ?? axisColor} strokeDasharray={dashArrayFor(event.dash)} strokeWidth={1} />
    )));
  const cartesianTooltip = <CustomTooltip labelFormatter={xTooltip} valueFormatter={yTooltipValue} valueFormatterFor={valueFormatterFor} annotations={shownAnnotations} />;

  const chart = (() => { switch (widget.chart) {
    case "line": {
      const colorKey = widget.color?.field;
      const pivoted = colorKey && xKey && yKeys[0] ? pivotByColor(chartData, xKey, yKeys[0], colorKey) : null;
      const rows = pivoted ? pivoted.rows : chartData;
      const series = pivoted ? pivoted.series : allYKeys;
      // CI band: shade each series' yMin/yMax interval (a range <Area>) behind its
      // line. Needs a ComposedChart to mix Area + Line. Scalar or per-series map.
      const bandBounds = series.map((f) => ({ f, lo: boundColumn(widget.yMin, f), hi: boundColumn(widget.yMax, f) }));
      const hasBand = !colorKey && bandBounds.some((b) => b.lo && b.hi);
      const lineRows = hasBand
        ? rows.map((r) => {
            const o: Record<string, unknown> = { ...r };
            for (const b of bandBounds) {
              if (!b.lo || !b.hi) continue;
              const lo = Number(r[b.lo]), hi = Number(r[b.hi]);
              if (Number.isFinite(lo) && Number.isFinite(hi)) o[`__ci_${b.f}`] = [lo, hi];
            }
            return o;
          })
        : rows;
      const LineOrComposed = hasBand ? ComposedChart : LineChart;
      return (
        <ResponsiveContainer width="100%" height={chartHeight} onResize={(width) => setLabelBudget(monthTickBudget(width))}>
          <LineOrComposed data={lineRows} margin={cartesianMargin} {...rangeEvents}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey={xKey} {...commonAxisProps} dy={6} tickFormatter={xTick} {...sparseXAxisProps(rows, xKey, labelBudget, !widget.x?.format)} {...xLabelProps} />
            <YAxis yAxisId={leftAxisId} {...autoWidthYAxisProps} tickFormatter={yTick} domain={yDomain} />
            {rightYAxis}
            <Tooltip content={cartesianTooltip} />
            {series.length > 1 && <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} />}
            {hasBand && bandBounds.map((b, i) => (b.lo && b.hi ? (
              <Area data-dac-mark="" key={`ci-${b.f}`} yAxisId={axisIdFor(b.f)} type="monotone" dataKey={`__ci_${b.f}`} fill={colors[i % colors.length]} fillOpacity={CI_BAND_OPACITY} stroke="none" legendType="none" tooltipType="none" isAnimationActive={false} activeDot={passiveDot} />
            ) : null))}
            {series.map((field, i) => (
              <Line data-dac-mark=""
                key={field}
                yAxisId={axisIdFor(field)}
                type={seriesCurve(field, !colorKey)}
                dataKey={field}
                stroke={seriesColor(field, i, !colorKey)}
                strokeOpacity={seriesOpacity(field)}
                strokeDasharray={seriesDash(field, !colorKey)}
                strokeWidth={1.5}
                dot={interaction && showMarkers && rows.length <= 30 ? selectableDot(field, 2, seriesColor(field, i, !colorKey), true) : dotFor(rows.length, seriesColor(field, i, !colorKey))}
                activeDot={interaction ? selectableDot(field, 4, seriesColor(field, i, !colorKey)) : lineActiveDot}
                isAnimationActive={false}
              />
            ))}
            {renderRefs(widget, leftAxisId)}
            {annotationLines(leftAxisId)}
            {rangeHighlight}
          </LineOrComposed>
        </ResponsiveContainer>
      );
    }

    case "bar": {
      const colorKey = widget.color?.field;
      const pivoted = colorKey && xKey && yKeys[0] ? pivotByColor(chartData, xKey, yKeys[0], colorKey) : null;
      const series = pivoted ? pivoted.series : allYKeys;
      const isStacked = widget.stacked && !!colorKey;
      const rows = pivoted
        ? (widget.normalized ? normalizeRows(pivoted.rows, pivoted.series) : pivoted.rows)
        : chartData;
      const horizontal = widget.horizontal;
      const valueTick = widget.normalized ? formatPercentTick : yTick;
      const valueTooltip = widget.normalized ? formatPercentTick : yTooltipValue;
      const lastRadius: [number, number, number, number] = horizontal ? [0, 2, 2, 0] : [2, 2, 0, 0];
      // Error-bar caps: pair each series with its yMin/yMax columns (scalar for a
      // single series, or a per-series map for grouped bars) and precompute the
      // asymmetric offsets [value-lo, hi-value] that Recharts <ErrorBar> expects.
      const errBounds = series.map((f) => ({ f, lo: boundColumn(widget.yMin, f), hi: boundColumn(widget.yMax, f) }));
      const hasErr = !colorKey && errBounds.some((b) => b.lo && b.hi);
      const barRows = hasErr
        ? rows.map((r) => {
            const o: Record<string, unknown> = { ...r };
            for (const b of errBounds) {
              if (!b.lo || !b.hi) continue;
              const v = Number(r[b.f]), lo = Number(r[b.lo]), hi = Number(r[b.hi]);
              // Clamp to ≥0: if the estimate falls outside its interval, a raw
              // offset would go negative and Recharts draws an inverted cap.
              if (Number.isFinite(v) && Number.isFinite(lo) && Number.isFinite(hi)) o[`__err_${b.f}`] = [Math.max(0, v - lo), Math.max(0, hi - v)];
            }
            return o;
          })
        : rows;
      return (
        <ResponsiveContainer width="100%" height={chartHeight} onResize={(width) => setLabelBudget(monthTickBudget(width))}>
          <BarChart data={barRows} layout={horizontal ? "vertical" : "horizontal"} margin={cartesianMargin}>
            <CartesianGrid {...gridProps} vertical={horizontal} horizontal={!horizontal} />
            {horizontal ? (
              <>
                <XAxis type="number" {...commonAxisProps} dy={6} tickFormatter={valueTick} />
                <YAxis type="category" dataKey={xKey} {...commonAxisProps} width={80} tickFormatter={xTick} />
              </>
            ) : (
              <>
                <XAxis dataKey={xKey} {...commonAxisProps} dy={6} tickFormatter={xTick} {...sparseXAxisProps(rows, xKey, labelBudget, !widget.x?.format)} {...xLabelProps} />
                <YAxis yAxisId={leftAxisId} {...autoWidthYAxisProps} tickFormatter={valueTick} />
                {rightYAxis}
              </>
            )}
            <Tooltip content={<CustomTooltip labelFormatter={xTooltip} valueFormatter={valueTooltip} valueFormatterFor={widget.normalized ? undefined : valueFormatterFor} annotations={horizontal ? undefined : shownAnnotations} />} cursor={{ fill: gridColor, fillOpacity: 0.2 }} />
            {series.length > 1 && <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} />}
            {series.map((field, i) => (
              <Bar data-dac-mark=""
                key={field}
                yAxisId={horizontal ? undefined : axisIdFor(field)}
                dataKey={field}
                fill={seriesColor(field, i, !colorKey)}
                stackId={isStacked ? "stack" : undefined}
                radius={isStacked && i < series.length - 1 ? undefined : lastRadius}
                onClick={interaction ? (entry) => selectRow(entry.payload, field) : undefined}
                style={markStyle}
                isAnimationActive={false}
              >
                {interaction && rows.map((row, index) => (
                  <Cell key={index} opacity={selectionOpacity(row, field)} {...keyboardMark(row, field)} />
                ))}
                {hasErr && errBounds[i].lo && errBounds[i].hi && (
                  <ErrorBar dataKey={`__err_${field}`} width={4} strokeWidth={1} stroke="#374151" direction={horizontal ? "x" : "y"} />
                )}
              </Bar>
            ))}
            {renderRefs(widget, horizontal ? undefined : leftAxisId)}
            {!horizontal && annotationLines(leftAxisId)}
          </BarChart>
        </ResponsiveContainer>
      );
    }

    case "area": {
      const colorKey = widget.color?.field;
      const pivoted = colorKey && xKey && yKeys[0] ? pivotByColor(chartData, xKey, yKeys[0], colorKey) : null;
      const rows = pivoted ? pivoted.rows : chartData;
      const series = pivoted ? pivoted.series : allYKeys;
      // CI band: a translucent range <Area> per series (yMin/yMax) behind the fill.
      const bandBounds = series.map((f) => ({ f, lo: boundColumn(widget.yMin, f), hi: boundColumn(widget.yMax, f) }));
      const hasBand = !colorKey && bandBounds.some((b) => b.lo && b.hi);
      const areaRows = hasBand
        ? rows.map((r) => {
            const o: Record<string, unknown> = { ...r };
            for (const b of bandBounds) {
              if (!b.lo || !b.hi) continue;
              const lo = Number(r[b.lo]), hi = Number(r[b.hi]);
              if (Number.isFinite(lo) && Number.isFinite(hi)) o[`__ci_${b.f}`] = [lo, hi];
            }
            return o;
          })
        : rows;
      return (
        <ResponsiveContainer width="100%" height={chartHeight} onResize={(width) => setLabelBudget(monthTickBudget(width))}>
          <AreaChart data={areaRows} margin={cartesianMargin} {...rangeEvents}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey={xKey} {...commonAxisProps} dy={6} tickFormatter={xTick} {...sparseXAxisProps(rows, xKey, labelBudget, !widget.x?.format)} {...xLabelProps} />
            <YAxis yAxisId={leftAxisId} {...autoWidthYAxisProps} tickFormatter={yTick} domain={yDomain} />
            {rightYAxis}
            <Tooltip content={cartesianTooltip} />
            {series.length > 1 && <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} />}
            {hasBand && bandBounds.map((b, i) => (b.lo && b.hi ? (
              <Area data-dac-mark="" key={`ci-${b.f}`} yAxisId={axisIdFor(b.f)} type="monotone" dataKey={`__ci_${b.f}`} fill={colors[i % colors.length]} fillOpacity={CI_BAND_OPACITY} stroke="none" legendType="none" tooltipType="none" isAnimationActive={false} activeDot={passiveDot} />
            ) : null))}
            {series.map((field, i) => (
              <Area data-dac-mark=""
                key={field}
                yAxisId={axisIdFor(field)}
                type={seriesCurve(field, !colorKey)}
                dataKey={field}
                stroke={seriesColor(field, i, !colorKey)}
                strokeOpacity={seriesOpacity(field)}
                fill={seriesColor(field, i, !colorKey)}
                strokeDasharray={seriesDash(field, !colorKey)}
                dot={interaction && showMarkers && rows.length <= 30 ? selectableDot(field, 2, seriesColor(field, i, !colorKey)) : dotFor(rows.length)}
                fillOpacity={0.06 * seriesOpacity(field)}
                activeDot={interaction ? selectableDot(field, 4, seriesColor(field, i, !colorKey)) : passiveDot}
                strokeWidth={1.5}
                isAnimationActive={false}
              />
            ))}
            {renderRefs(widget, leftAxisId)}
            {annotationLines(leftAxisId)}
            {rangeHighlight}
          </AreaChart>
        </ResponsiveContainer>
      );
    }

    case "pie": {
      const nameKey = widget.label || xKey || "label";
      // Rename only at the display layer (label/legend/tooltip) so the underlying
      // data is never mutated; Cells key colours off the raw label.
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <PieChart>
            <Pie data-dac-mark=""
              data={chartData}
              onClick={interaction ? (entry) => selectRow(entry.payload) : undefined}
              // A shape, not Cell props: Recharts forces tabIndex -1 on sectors and copies Cell props onto labels.
              shape={interaction ? (props) => <Sector {...props} {...keyboardMark(props.payload)} /> : undefined}
              dataKey={valueKey}
              nameKey={nameKey}
              cx="50%"
              cy="45%"
              outerRadius={75}
              innerRadius={40}
              strokeWidth={0}
              isAnimationActive={false}
              label={({ name, percent }: { name?: string; percent?: number }) =>
                `${sliceLabel(name)} ${((percent ?? 0) * 100).toFixed(0)}%`
              }
              labelLine={false}
              style={AXIS_STYLE}
            >
              {/* Recharts copies Cell props onto slice labels; never clobber the Pie's label style. */}
              {chartData.map((row, i) => (
                <Cell key={i} fill={sliceColor(row[nameKey], i)} opacity={selectionOpacity(row)} {...(markStyle && { style: { ...AXIS_STYLE, ...markStyle } })} />
              ))}
            </Pie>
            <Tooltip content={<CustomTooltip nameFormatter={sliceLabel} valueFormatter={valueFmt} />} />
            <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} formatter={(value) => sliceLabel(value)} />
          </PieChart>
        </ResponsiveContainer>
      );
    }

    case "scatter": {
      const xIsNumeric = widget.x?.type
        ? widget.x.type === "number"
        : chartData.length > 0 && typeof chartData[0][xKey!] === "number";
      const yIsNumeric = widget.y?.type
        ? widget.y.type === "number"
        : chartData.length > 0 && typeof chartData[0][yKeys[0] ?? ""] === "number";
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <ScatterChart margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey={xKey} name={widget.x?.title ?? xKey} {...commonAxisProps} dy={6}
              tickFormatter={xIsNumeric ? xNumberTick : xTick} {...xLabelProps}
              type={xIsNumeric ? "number" : "category"} allowDuplicatedCategory={false} />
            <YAxis dataKey={yKeys[0]} name={widget.y?.title ?? yKeys[0]}
              {...(yIsNumeric ? autoWidthYAxisProps : commonAxisProps)}
              tickFormatter={yTick} type={yIsNumeric ? "number" : "category"} />
            <Tooltip content={cartesianTooltip} />
            <Scatter data-dac-mark="" data={chartData} fill={colors[0]} r={3} isAnimationActive={false} onClick={interaction ? (entry) => selectRow(entry.payload) : undefined} style={markStyle}>
              {interaction && chartData.map((row, index) => <Cell key={index} opacity={selectionOpacity(row)} {...keyboardMark(row)} />)}
            </Scatter>
          </ScatterChart>
        </ResponsiveContainer>
      );
    }

    case "bubble": {
      const xIsNumeric = widget.x?.type
        ? widget.x.type === "number"
        : chartData.length > 0 && typeof chartData[0][xKey!] === "number";
      const yIsNumeric = widget.y?.type
        ? widget.y.type === "number"
        : chartData.length > 0 && typeof chartData[0][yKeys[0] ?? ""] === "number";
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <ScatterChart margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey={xKey} name={widget.x?.title ?? xKey} {...commonAxisProps} dy={6}
              type={xIsNumeric ? "number" : "category"} allowDuplicatedCategory={false}
              tickFormatter={xIsNumeric ? xNumberTick : xTick} {...xLabelProps} />
            <YAxis dataKey={yKeys[0]} name={widget.y?.title ?? yKeys[0]}
              {...(yIsNumeric ? autoWidthYAxisProps : commonAxisProps)}
              tickFormatter={yTick} type={yIsNumeric ? "number" : "category"} />
            <ZAxis dataKey={widget.size} range={[40, 500]} name={widget.size} />
            <Tooltip content={cartesianTooltip} />
            <Scatter data-dac-mark="" data={chartData} fill={colors[0]} fillOpacity={0.6} isAnimationActive={false} onClick={interaction ? (entry) => selectRow(entry.payload) : undefined} style={markStyle}>
              {interaction && chartData.map((row, index) => <Cell key={index} opacity={selectionOpacity(row)} {...keyboardMark(row)} />)}
            </Scatter>
          </ScatterChart>
        </ResponsiveContainer>
      );
    }

    case "combo": {
      const yFields = allYKeys;
      const lineSet = new Set(widget.lines ?? []);
      return (
        <ResponsiveContainer width="100%" height={chartHeight} onResize={(width) => setLabelBudget(monthTickBudget(width))}>
          <ComposedChart data={chartData} margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey={xKey} {...commonAxisProps} dy={6} tickFormatter={xTick} {...sparseXAxisProps(chartData, xKey, labelBudget, !widget.x?.format)} {...xLabelProps} />
            <YAxis yAxisId={leftAxisId} {...autoWidthYAxisProps} tickFormatter={yTick} domain={yDomain} />
            {rightYAxis}
            <Tooltip content={cartesianTooltip} />
            <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} />
            {yFields.map((field, i) =>
              lineSet.has(field) ? (
                <Line data-dac-mark=""
                  key={field}
                  yAxisId={axisIdFor(field)}
                  type={seriesCurve(field, true)}
                  dataKey={field}
                  stroke={seriesColor(field, i, true)}
                  strokeDasharray={seriesDash(field, true)}
                  strokeWidth={1.5}
                  dot={interaction && showMarkers && chartData.length <= 30 ? selectableDot(field, 2, seriesColor(field, i, true), true) : dotFor(chartData.length, seriesColor(field, i, true))}
                  activeDot={interaction ? selectableDot(field, 4, seriesColor(field, i, true)) : passiveDot}
                  isAnimationActive={false}
                />
              ) : (
                <Bar data-dac-mark=""
                  key={field}
                  yAxisId={axisIdFor(field)}
                  dataKey={field}
                  fill={seriesColor(field, i, true)}
                  radius={[2, 2, 0, 0]}
                  onClick={interaction ? (entry) => selectRow(entry.payload) : undefined}
                  style={markStyle}
                  isAnimationActive={false}
                >
                  {interaction && chartData.map((row, index) => <Cell key={index} opacity={selectionOpacity(row)} {...keyboardMark(row)} />)}
                </Bar>
              ),
            )}
            {annotationLines(leftAxisId)}
          </ComposedChart>
        </ResponsiveContainer>
      );
    }

    case "histogram": {
      const histData = buildHistogramData(chartData, xKey!, widget.bins || 10, widget.x?.format ? xTick : undefined);
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <BarChart data={histData} margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey="bin" {...commonAxisProps} dy={6} angle={-30} textAnchor="end" height={50} />
            <YAxis {...autoWidthYAxisProps} tickFormatter={formatYTick} />
            <Tooltip content={<CustomTooltip />} />
            <Bar data-dac-mark="" dataKey="count" fill={colors[0]} radius={[2, 2, 0, 0]} isAnimationActive={false} />
          </BarChart>
        </ResponsiveContainer>
      );
    }

    case "boxplot": {
      const yField = yKeys[0] ?? "value";
      const boxData = buildBoxplotData(chartData, xKey!, yField);
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <ComposedChart data={boxData} margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey="category" {...commonAxisProps} dy={6} {...xLabelProps} />
            <YAxis {...autoWidthYAxisProps} tickFormatter={yTick} />
            <Tooltip content={cartesianTooltip} />
            {/* Invisible base to offset */}
            <Bar dataKey="min" fill="transparent" stackId="box" isAnimationActive={false} />
            {/* Q1 to median */}
            <Bar data-dac-mark="" dataKey="_q1ToMedian" fill={colors[0]} fillOpacity={0.3} stackId="box" radius={[0, 0, 0, 0]} name="Q1–Median" isAnimationActive={false} onClick={(entry) => selection.select(entry.payload.datum)} style={markStyle}>
              {boxData.map((entry, i) => <Cell key={i} opacity={selection.opacity(entry.datum as Record<string, unknown>)} {...(entry._q1ToMedian ? keyboardMark(entry.datum as Record<string, unknown>) : {})} />)}
            </Bar>
            {/* Median to Q3 */}
            <Bar data-dac-mark="" dataKey="_medianToQ3" fill={colors[0]} fillOpacity={0.5} stackId="box" radius={[0, 0, 0, 0]} name="Median–Q3" isAnimationActive={false} onClick={(entry) => selection.select(entry.payload.datum)} style={markStyle}>
              {boxData.map((entry, i) => <Cell key={i} opacity={selection.opacity(entry.datum as Record<string, unknown>)} {...(entry._q1ToMedian ? {} : keyboardMark(entry.datum as Record<string, unknown>))} />)}
            </Bar>
          </ComposedChart>
        </ResponsiveContainer>
      );
    }

    case "funnel":
      return (
        <FunnelChart
          selection={selection}
          data={chartData}
          labelKey={widget.label || xKey || "label"}
          valueKey={valueKey}
          colors={colors}
          slices={widget.slices}
          tokens={tokens}
          height={chartHeight}
          horizontal={widget.horizontal}
          valueFmt={valueFmt}
        />
      );

    case "sankey": {
      const sankeyData = buildSankeyData(
        chartData,
        widget.source || "source",
        widget.target || "target",
        valueKey,
      );
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <Sankey
            data={sankeyData}
            node={(node) => <rect x={node.x} y={node.y} width={node.width} height={node.height}
              fill={colors[0]} fillOpacity={0.8} {...markProps(selection, sankeyData.nodes[node.index]?.datum ?? {})} />}
            link={(link) => <path
              d={`M${link.sourceX},${link.sourceY}C${link.sourceControlX},${link.sourceY} ${link.targetControlX},${link.targetY} ${link.targetX},${link.targetY}`}
              fill="none" stroke={colors[0]} strokeOpacity={0.25} strokeWidth={Math.max(1, link.linkWidth)}
              {...markProps(selection, sankeyData.links[link.index]?.datum ?? {})} />}
            nodePadding={16}
            margin={{ top: 8, right: 8, bottom: 8, left: 8 }}
          >
            <Tooltip content={<CustomTooltip valueFormatter={valueFmt} />} />
          </Sankey>
        </ResponsiveContainer>
      );
    }

    case "heatmap":
      return (
        <HeatmapChart
          selection={selection}
          data={chartData}
          xKey={xKey!}
          yKey={yKeys[0] ?? "y"}
          valueKey={valueKey}
          xTitle={widget.x?.title}
          axisColor={axisColor}
          showValues={widget.showValues}
          valueFmt={valueFmt}
          colorScale={widget.colorScale}
          tokens={tokens}
        />
      );

    case "calendar":
      return (
        <CalendarHeatmap
          selection={selection}
          data={chartData}
          dateKey={xKey!}
          valueFmt={valueFmt}
          valueKey={valueKey}
          colors={colors}
          axisColor={axisColor}
        />
      );

    case "sparkline":
      return (
        <ResponsiveContainer width="100%" height={60}>
          <LineChart data={chartData} margin={{ top: 4, right: 4, bottom: 4, left: 4 }}>
            <XAxis dataKey={xKey} hide />
            <YAxis
              hide
              domain={
                widget.y?.beginAtZero
                  ? [(min: number) => Math.min(0, min), (max: number) => Math.max(0, max)]
                  : ["dataMin", "dataMax"]
              }
            />
            {yKeys.map((field, i) => (
              <Line data-dac-mark=""
                key={field}
                type="monotone"
                dataKey={field}
                stroke={colors[i % colors.length]}
                strokeWidth={1.5}
                dot={interaction && showMarkers && chartData.length <= 30 ? selectableDot(field, 2, colors[i % colors.length], true) : false}
                activeDot={interaction ? selectableDot(field, 4, colors[i % colors.length], true) : passiveDot}
                isAnimationActive={false}
              />
            ))}
            <Tooltip content={cartesianTooltip} />
          </LineChart>
        </ResponsiveContainer>
      );

    case "waterfall": {
      const wfData = buildWaterfallData(chartData, xKey!, yKeys[0] ?? "value");
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <BarChart data={wfData} margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey="name" {...commonAxisProps} dy={6} tickFormatter={xTick} {...xLabelProps} />
            <YAxis {...autoWidthYAxisProps} tickFormatter={yTick} />
            <Tooltip content={cartesianTooltip} />
            <Bar dataKey="base" fill="transparent" stackId="wf" isAnimationActive={false} />
            <Bar data-dac-mark="" dataKey="value" stackId="wf" radius={[2, 2, 0, 0]} isAnimationActive={false}
              onClick={(entry) => selection.select(entry.payload.datum)} style={markStyle}>
              {wfData.map((entry, i) => (
                <Cell key={i} fill={entry.fill === "positive" ? colors[0] : colors[3] ?? "#DC2626"} opacity={selection.opacity(entry.datum)} {...keyboardMark(entry.datum)} />
              ))}
            </Bar>
          </BarChart>
        </ResponsiveContainer>
      );
    }

    case "xmr": {
      const yField = yKeys[0] ?? "value";
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <LineChart data={chartData} margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            <XAxis dataKey={xKey} {...commonAxisProps} dy={6} tickFormatter={xTick} {...xLabelProps} />
            <YAxis {...autoWidthYAxisProps} tickFormatter={yTick} />
            <Tooltip content={cartesianTooltip} />
            <Line data-dac-mark="" type="monotone" dataKey={yField} stroke={colors[0]} strokeWidth={1.5} dot={interaction ? selectableDot(yField, 2, colors[0], true) : { r: 2, strokeWidth: 0, fill: colors[0] }} activeDot={interaction ? selectableDot(yField, 4, colors[0], true) : passiveDot} isAnimationActive={false} />
            {typeof widget.yMin === "string" && (
              <Line data-dac-mark="" type="monotone" dataKey={widget.yMin} stroke={colors[3] ?? "#DC2626"} strokeWidth={1} strokeDasharray="4 4" dot={false} isAnimationActive={false} activeDot={passiveDot} />
            )}
            {typeof widget.yMax === "string" && (
              <Line data-dac-mark="" type="monotone" dataKey={widget.yMax} stroke={colors[3] ?? "#DC2626"} strokeWidth={1} strokeDasharray="4 4" dot={false} isAnimationActive={false} activeDot={passiveDot} />
            )}
            {yKeys.length > 1 && (
              <Line data-dac-mark="" type="monotone" dataKey={yKeys[1]} stroke={colors[1]} strokeWidth={1} strokeDasharray="6 3" dot={false} isAnimationActive={false} activeDot={passiveDot} />
            )}
          </LineChart>
        </ResponsiveContainer>
      );
    }

    case "dumbbell":
      return (
        <DumbbellChart
          selection={selection}
          formatterFor={(field) => buildAxisFormatter(widget.y, formatTooltipValue, field)}
          data={chartData}
          xKey={xKey!}
          yFields={yKeys}
          colors={colors}
          axisColor={axisColor}
          gridColor={gridColor}
        />
      );

    case "gauge": {
      const targetKey = widget.target;
      const first = chartData[0] ?? {};
      const current = Number(first[valueKey]) || 0;
      const target = targetKey ? Number(first[targetKey]) || 0 : 100;
      return (
        <GaugeChart
          current={current}
          target={target}
          valueFmt={valueFmt}
          colors={colors}
          axisColor={axisColor}
          gridColor={gridColor}
        />
      );
    }

    case "treemap": {
      const labelKey = widget.label || xKey || "label";
      const tmData = chartData.map((d, i) => ({
        name: sliceLabel(d[labelKey]),
        datum: d,
        size: Number(d[valueKey]) || 0,
        fill: sliceColor(d[labelKey], i),
      }));
      return (
        <ResponsiveContainer width="100%" height={240}>
          <Treemap
            data={tmData}
            dataKey="size"
            nameKey="name"
            stroke="var(--dac-surface)"
            content={(node) => <TreemapCell {...node} selection={selection} />}
            isAnimationActive={false}
          >
            <Tooltip content={<CustomTooltip valueFormatter={valueFmt} />} />
          </Treemap>
        </ResponsiveContainer>
      );
    }

    case "radar": {
      const yFields = yKeys;
      return (
        <ResponsiveContainer width="100%" height={240}>
          <RadarChart data={chartData} margin={{ top: 8, right: 24, bottom: 8, left: 24 }}>
            <PolarGrid stroke={gridColor} strokeOpacity={0.5} />
            <PolarAngleAxis dataKey={xKey} tick={{ ...AXIS_STYLE, fill: axisColor }} />
            <PolarRadiusAxis tick={{ ...AXIS_STYLE, fill: axisColor }} axisLine={false} tickFormatter={yTick} />
            <Tooltip content={cartesianTooltip} />
            {yFields.length > 1 && <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} />}
            {yFields.map((field, i) => (
              <Radar
                key={field}
                name={field}
                dataKey={field}
                stroke={colors[i % colors.length]}
                fill={colors[i % colors.length]}
                fillOpacity={0.15}
                strokeWidth={1.5}
                dot={interaction ? (dot) => selectableDot(field, 3, colors[i % colors.length], true)({ ...dot, cx: dot.cx ?? (dot as { x?: number }).x, cy: dot.cy ?? (dot as { y?: number }).y }) : false}
                activeDot={interaction ? false : undefined}
                isAnimationActive={false}
              />
            ))}
          </RadarChart>
        </ResponsiveContainer>
      );
    }

    case "candlestick":
      return (
        <CandlestickChart
          selection={selection}
          data={chartData}
          xKey={xKey!}
          openKey={widget.open || "open"}
          highKey={widget.high || "high"}
          lowKey={widget.low || "low"}
          closeKey={widget.close || "close"}
          valueFmt={buildAxisFormatter(widget.y ?? { field: widget.close || "close" }, formatTooltipValue, widget.close || "close")}
          tickFmt={buildTickFormatter(widget.y ?? { field: widget.close || "close" }, formatYTick, widget.close || "close")}
          colors={colors}
          axisColor={axisColor}
          gridColor={gridColor}
        />
      );

    case "forest": {
      // Point estimate + CI interval per category as a native dot + whisker
      // (Recharts Scatter + ErrorBar). Horizontal (default, matches cloud) puts the
      // value on x; horizontal: false gives a vertical dot-and-whisker (B1 style).
      // Grey when the interval spans 0 (not significant); coloured by series when
      // grouped.
      const horizontal = widget.horizontal !== false;
      const catField = xKey ?? "";
      const multi = yKeys.length > 1;
      // Grouped forests would draw every series on the same category line, so the
      // dots/whiskers overlap. Recharts has no native dodge for Scatter, so the
      // category axis runs as a numeric "slot" axis (one integer per category, ticks
      // relabelled with the names) and each series gets a small offset within its
      // slot. Single-series forests keep the plain category axis.
      const cats: string[] = [];
      for (const r of chartData) {
        const c = String(r[catField] ?? "");
        if (!cats.includes(c)) cats.push(c);
      }
      const n = yKeys.length;
      const seriesOffset = (si: number) => (multi ? (si - (n - 1) / 2) * (0.3 / (n - 1)) : 0);
      const forestSeries = yKeys.map((f, si) => {
        const loCol = boundColumn(widget.yMin, f);
        const hiCol = boundColumn(widget.yMax, f);
        const off = seriesOffset(si);
        const pts = chartData.map((r) => {
          const est = Number(r[f]);
          const lo = loCol ? Number(r[loCol]) : NaN;
          const hi = hiCol ? Number(r[hiCol]) : NaN;
          const cat = String(r[catField] ?? "");
          const hasCI = Number.isFinite(lo) && Number.isFinite(hi);
          const [low, high] = hasCI ? (lo <= hi ? [lo, hi] : [hi, lo]) : [est, est];
          const spansZero = low <= 0 && high >= 0;
          const err = hasCI ? [Math.max(0, est - low), Math.max(0, high - est)] : undefined;
          const catPos: number | string = multi ? cats.indexOf(cat) + off : cat;
          return horizontal ? { x: est, y: catPos, err, spansZero, datum: r } : { x: catPos, y: est, err, spansZero, datum: r };
        });
        return { field: f, pts, color: colors[si % colors.length] };
      });
      const slotAxisProps = {
        type: "number" as const,
        domain: [-0.5, cats.length - 0.5] as [number, number],
        ticks: cats.map((_, i) => i),
        tickFormatter: (v: unknown) => xTick(cats[Math.round(Number(v))] ?? ""),
        allowDecimals: false,
      };
      return (
        <ResponsiveContainer width="100%" height={chartHeight}>
          <ScatterChart margin={cartesianMargin}>
            <CartesianGrid {...gridProps} />
            {horizontal ? (
              <>
                <XAxis type="number" dataKey="x" {...commonAxisProps} dy={6} tickFormatter={yTick} />
                {multi
                  ? <YAxis dataKey="y" {...commonAxisProps} width={80} {...slotAxisProps} />
                  : <YAxis type="category" dataKey="y" {...commonAxisProps} width={80} tickFormatter={xTick} />}
              </>
            ) : (
              <>
                {multi
                  ? <XAxis dataKey="x" {...commonAxisProps} dy={6} {...slotAxisProps} {...xLabelProps} />
                  : <XAxis type="category" dataKey="x" {...commonAxisProps} dy={6} tickFormatter={xTick} {...xLabelProps} />}
                <YAxis type="number" dataKey="y" {...autoWidthYAxisProps} tickFormatter={yTick} />
              </>
            )}
            <ZAxis range={[36, 36]} />
            <Tooltip content={cartesianTooltip} cursor={{ strokeDasharray: "3 3" }} />
            {multi && <Legend content={(props) => <div data-dac-control><DefaultLegendContent {...props} /></div>} wrapperStyle={AXIS_STYLE} iconSize={7} />}
            {horizontal
              ? <ReferenceLine x={0} stroke={REF_LINE_COLOR} strokeDasharray="4 4" />
              : <ReferenceLine y={0} stroke={REF_LINE_COLOR} strokeDasharray="4 4" />}
            {forestSeries.map((s) => (
              <Scatter data-dac-mark="" key={s.field} name={s.field} data={s.pts} fill={multi ? s.color : FOREST_SIG} isAnimationActive={false}
                onClick={(entry) => selection.select(entry.payload.datum)} style={markStyle}>
                {s.pts.map((p, pi) => <Cell key={pi} fill={multi ? s.color : p.spansZero ? FOREST_NOSIG : FOREST_SIG} opacity={selection.opacity(p.datum)} {...keyboardMark(p.datum)} />)}
                <ErrorBar dataKey="err" width={4} strokeWidth={1.5} stroke={multi ? s.color : "#374151"} direction={horizontal ? "x" : "y"} />
              </Scatter>
            ))}
            {renderRefs(widget)}
          </ScatterChart>
        </ResponsiveContainer>
      );
    }

    default:
      return <div className="text-[var(--dac-text-muted)] text-xs">Unknown chart: {widget.chart}</div>;
  } })();
  if (!annotationWarning) return chart;
  return (
    <div className="relative">
      {chart}
      <span data-dac-control role="img" aria-label={annotationWarning} title={annotationWarning}
        className="absolute top-0 right-1 text-[11px] leading-none text-[var(--dac-error)]">⚠</span>
    </div>
  );
}
