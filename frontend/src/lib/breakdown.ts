import type { Dashboard, Widget } from "../types/dashboard";
import { formatForField } from "./format";

const REF = /^\{\{\s*filters\.(\w+)\s*\}\}$/;

/**
 * Points fields written as `{{ filters.<breakdown or metrics filter> }}` at the selected option:
 * chart `x` takes its first dimension and `color` the second (unless color is set); `y.field` and
 * `metrics` take its metrics; a table column becomes one column per selected dimension and metric.
 */
export function resolveBreakdown(widget: Widget, dashboard: Pick<Dashboard, "filters" | "queries">, values: Record<string, unknown>): Widget {
  const resolvedTabs = widget.tabs?.map((tab) => resolveBreakdown(tab, dashboard, values));
  const tabs = resolvedTabs?.some((tab, i) => tab !== widget.tabs![i]) ? resolvedTabs : undefined;
  const breakdown = (field: unknown) => {
    const name = typeof field === "string" ? REF.exec(field.trim())?.[1] : undefined;
    return dashboard.filters?.find((f) => f.name === name && (f.type === "breakdown" || f.type === "metric_picker"));
  };
  const selected = (field: unknown) => {
    const filter = breakdown(field);
    // A reference with no selected option resolves to no fields.
    const none: { dimensions?: string[]; metrics?: string[] } = {};
    return filter && (filter.options?.breakdown?.find((o) => o.label === values[filter.name]) ?? none);
  };
  const dims = (field: unknown) => selected(field)?.dimensions?.map((d) => d.split(":")[0]) ?? (breakdown(field) && []);
  const fields = (field: unknown) => {
    const option = selected(field);
    return option && [...(option.dimensions ?? []).map((d) => d.split(":")[0]), ...(option.metrics ?? [])];
  };
  // A `{{ }}` entry becomes the selected metrics; repeated metrics are kept once.
  const metrics = (list: string[]) => list.some(breakdown)
    ? [...new Set(list.flatMap((m) => {
      const option = selected(m);
      return option ? option.metrics ?? [] : [m];
    }))]
    : undefined;
  const x = dims(widget.x?.field);
  const color = dims(widget.color?.field);
  const y = widget.y && metrics([widget.y.field].flat());
  const widgetMetrics = widget.metrics && metrics(widget.metrics);
  // An inherited value copies y's field, so it may hold the same reference; take the first selected metric.
  const value = widget.value?.field ? metrics([widget.value.field]) : undefined;
  // Columns written for a referenced option's dimensions or metrics keep their own settings and show
  // only while selected or fixed in the query; the `{{ filters.x }}` column becomes the selected fields.
  const refs = widget.columns?.map((column) => fields(column.name)).filter((names) => names) ?? [];
  const optionFields = new Set(widget.columns?.flatMap((column) => breakdown(column.name)?.options?.breakdown
    ?.flatMap((o) => [...(o.dimensions ?? []).map((d) => d.split(":")[0]), ...(o.metrics ?? [])]) ?? []));
  const query = widget.query ? dashboard.queries?.[widget.query] : undefined;
  const fixed = [...(widget.dimensions ?? []).map((d) => d.name), ...(query?.dimensions ?? []).map((d) => d.name),
    ...(widget.metrics ?? []), ...(query?.metrics ?? [])];
  const added = new Set<string>(); // fields already placed by a `{{ }}` column
  const columns = refs.length
    ? widget.columns!.flatMap((column) => {
      const names = fields(column.name);
      if (!names) return refs.some((chosen) => chosen!.includes(column.name)) || !optionFields.has(column.name)
        || fixed.includes(column.name) ? [column] : [];
      return names.filter((name) => !widget.columns!.some((c) => c.name === name) && !added.has(name) && added.add(name))
        // A per-metric number format (`{fields}`) gives each selected metric its own format.
        .map((name) => ({ ...column, name, number: formatForField(column.number, name), ...(names.length > 1 && { label: undefined }) }));
    })
    : undefined;
  // Only bar/line/area split a single y series by color; a right axis (y2) can't be split.
  const autoColor = !widget.color && !widget.y2 && ["bar", "line", "area"].includes(widget.chart ?? "")
    && (y ?? [widget.y?.field ?? []].flat()).length === 1 ? x?.[1] : undefined;
  if (!tabs && !x && !color && !y && !value && !widgetMetrics && !columns) return widget;
  return {
    ...widget,
    ...(tabs && { tabs }),
    ...(columns && { columns }),
    ...(widgetMetrics && { metrics: widgetMetrics }),
    ...(y && { y: { ...widget.y!, field: y.length === 1 ? y[0] : y } }),
    ...(value?.[0] && { value: { ...widget.value!, field: value[0] } }),
    ...(x?.[0] && { x: { ...widget.x!, field: x[0] } }),
    ...((color?.[0] || autoColor) && { color: { field: color?.[0] ?? autoColor! } }),
  };
}
