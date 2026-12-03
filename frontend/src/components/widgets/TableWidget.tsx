import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent } from "react";
import type { AxisEncoding, DisplayFormat, FormatLayer, Widget, WidgetData } from "../../types/dashboard";
import { axisField, buildAxisFormatter, buildTableNumberFormatter } from "../../lib/format";
import { useTokens } from "../../themes/TemplateProvider";
import { cellStyle, isGradient, resolveScale, toNumber, type ResolvedScale } from "./conditionalFormat";
import { pivotCellDimensions, pivotData, pivotFormats } from "./pivot";
import { SparklineCell } from "./SparklineCell";
import { dashboardImageSrc } from "../../lib/dashboardImage";
import { parseSparklineSeries, sumSparklineSeries, type SparklinePoint } from "./sparkline";
import { buildColumnGroups, buildColumnGroupOutline, collapsedColumnNames, type ColumnGroupState } from "./columnGroups";
import { ColumnGroupToggle } from "./ColumnGroupToggle";
import { useCrossFilters } from "../../hooks/useCrossFilter";

interface Props {
  widget: Widget;
  data?: WidgetData;
}

type SortDirection = "asc" | "desc";

const MIN_COLUMN_WIDTH = 80;
const DEFAULT_MAX_COLUMN_WIDTH = 450;

// Hover and keyboard focus reveal a header's sort and pin controls, which widen
// it. Read widths with every header at rest so the pointer can't widen a column.
// Sort arrows keep their space while reading so a later sort still fits the label.
function readHeadersAtRest<T>(row: Element | null | undefined, read: () => T): T {
  row?.setAttribute("data-measuring", "");
  try {
    return read();
  } finally {
    row?.removeAttribute("data-measuring");
  }
}

// Width of an element's text, even when its box clips it.
function textWidth(element: HTMLElement) {
  const range = document.createRange();
  range.selectNodeContents(element);
  return range.getBoundingClientRect().width;
}

// Narrowest width that shows a header's whole label and sort arrow. A rounded
// down cell width can fall a fraction of a pixel short and clip the label.
function headerContentWidth(th: Element) {
  const button = th.querySelector<HTMLElement>("button.group");
  const label = button?.querySelector<HTMLElement>("[data-column-label]");
  if (!button || !label) return 0;
  const style = getComputedStyle(button);
  const arrow = button.querySelector("[data-sort-indicator]")?.getBoundingClientRect().width ?? 0;
  return Math.ceil(
    textWidth(label) + parseFloat(style.paddingLeft) + parseFloat(style.paddingRight) + (arrow ? arrow + parseFloat(style.columnGap) : 0),
  );
}

interface SortState {
  column: string;
  direction: SortDirection;
}

interface TableColumn {
  name: string;
  label: string;
  type?: "text" | "image" | "sparkline"; // structured sparkline data or ordinary cell rendering
  number?: DisplayFormat; // value display (currency | number | d3-format)
  x?: AxisEncoding; // sparkline point x key/type/format
  y?: AxisEncoding; // sparkline point y key/type/format/domain
  align?: "left" | "center" | "right"; // text-alignment override (header + body)
  border?: "left" | "right" | "both"; // non-colour vertical group border on this edge
  frozen?: boolean; // freeze to the left; frozen columns render first
  format?: FormatLayer[]; // effective layers (own, or the mirrored column's if `like`)
  idx: number; // own data index (drives the displayed value)
  colorIdx: number; // data index whose value drives coloring (own, or `like` source)
}

// Effective column alignment (header + body): an explicit `align` override wins,
// else numbers fall right and text left. Returns the text- and justify- classes.
// Exact match first; fall back to case-insensitive for uppercasing warehouses.
function resultIndex(columns: { name: string }[], name: string) {
  const exact = columns.findIndex((c) => c.name === name);
  return exact >= 0 ? exact : columns.findIndex((c) => c.name.toLowerCase() === name.toLowerCase());
}

function alignClasses(align: TableColumn["align"], numeric: boolean) {
  const a = align === "left" || align === "center" || align === "right" ? align : numeric ? "right" : "left";
  return {
    text: a === "center" ? "text-center" : a === "right" ? "text-right" : "text-left",
    justify: a === "center" ? "justify-center" : a === "right" ? "justify-end" : "justify-start",
  };
}

// Shared stand-in for rows that build no cross-filter dimensions.
const NO_DIMENSIONS: Record<string, unknown> = {};

export function TableWidget({ widget, data }: Props) {
  const interactions = useCrossFilters(widget, data);
  const [sort, setSort] = useState<SortState | null>(null);
  const [columnWidths, setColumnWidths] = useState<Record<string, number>>({});
  const [autoColumnWidths, setAutoColumnWidths] = useState<Record<string, number>>({});
  const [columnMaxWidths, setColumnMaxWidths] = useState<Record<string, number>>({});
  // Visible columns when the widths were last measured to fill the widget.
  const [fillColumns, setFillColumns] = useState<string | null>(null);
  const [copiedCellKey, setCopiedCellKey] = useState<string | null>(null);
  const resizeRef = useRef<{ name: string; startX: number; startWidth: number; maxWidth: number } | null>(null);
  // Container resize that arrived mid-drag; replayed when the drag ends.
  const pendingRemeasureRef = useRef<(() => void) | null>(null);
  const copiedCellTimerRef = useRef<number | null>(null);
  const tokens = useTokens();
  const [pinOverrides, setPinOverrides] = useState(() => new Map<string, boolean>());
  // Identify group controls in declaration order, before frozen columns move left.
  const configuredColumnGroups = useMemo(() => buildColumnGroups(widget.columns ?? []), [widget.columns]);
  const columnGroups = useMemo(() => configuredColumnGroups.filter((group) => !group.hidden), [configuredColumnGroups]);
  const columnGroupsByMember = useMemo(() => new Map(
    configuredColumnGroups.flatMap((group) => group.columns.map((name) => [name, group] as const)),
  ), [configuredColumnGroups]);
  // Toggles last for the page view; a reload starts from the `collapsed` defaults.
  const [groupState, setGroupState] = useState<ColumnGroupState>({});
  const outlineRootRef = useRef<HTMLDivElement>(null);
  const focusGroupRef = useRef<string | null>(null);
  const toggleColumnGroup = (id: string, collapsed: boolean) => {
    focusGroupRef.current = id;
    setGroupState((current) => ({ ...current, [id]: !collapsed }));
  };

  const grandTotal = widget.type === "table" && !!widget.grandTotal;
  // Rows scroll inside the widget (like Cloud dashboards) instead of stretching the page.
  // The widget's own height caps them here; dac.css fills a fixed-height row and
  // otherwise caps them at 400px.
  const tableHeight = typeof widget.height === "string" && /^\d+(?:\.\d+)?$/.test(widget.height)
    ? Number(widget.height) : widget.height;
  const grandTotalOptions = typeof widget.grandTotal === "object" ? widget.grandTotal : {};
  const grandTotalLabel = grandTotalOptions.label ?? "Grand total";
  const grandTotalTop = grandTotalOptions.pin === "top";
  const stripeColor = typeof widget.striped === "object" ? widget.striped.color : undefined;
  const grandTotalValues = useMemo(() => {
    const result = grandTotal ? data?.grandTotal : undefined;
    if (!result?.rows[0]) return null;
    return new Map(result.columns.map((column, i) => [column.name.toLowerCase(), result.rows[0][i]]));
  }, [grandTotal, data?.grandTotal]);

  // A pivot reshapes the result client-side; the rest of the table renders the
  // reshaped `effData` exactly as it would a plain result set.
  const pivot = useMemo(() => {
    if (!widget.pivot || !data?.columns) return null;
    return pivotData(data.columns.map((c) => c.name), data.rows ?? [], widget.pivot);
  }, [widget.pivot, data]);
  const effData: WidgetData | undefined = useMemo(
    () => (pivot ? { ...data, columns: pivot.columns.map((name) => ({ name })), rows: pivot.rows } : data),
    [pivot, data],
  );

  const allColumns: TableColumn[] = useMemo(() => {
    if (!effData?.columns) return [];

    const meta = new Map((widget.columns ?? []).map((c) => [c.name, c]));
    // Model defaults for generated pivot columns, carried from each value's field.
    const formats = pivot && widget.pivot ? pivotFormats(pivot, widget.pivot, widget.columns) : undefined;
    const sources = new Set((data?.columns ?? []).map((c) => c.name.toLowerCase()));
    const isFrozen = (name: string) => {
      const pinSource = columnGroupsByMember.get(name)?.summary ?? name;
      return !pivot && (pinOverrides.get(pinSource) ?? meta.get(pinSource)?.frozen ?? false);
    };
    const isHidden = (name: string) =>
      (!pivot && columnGroupsByMember.get(name)?.hidden) || (meta.get(name)?.hidden ?? false);
    const raw =
      pivot || !widget.columns?.length
        ? effData.columns.map((col, idx) => {
            const m = meta.get(col.name);
            // A measure header that matches a source field (a value labelled `revenue`)
            // takes its value's format, not that field's: a count of revenue is not money.
            const borrowed = pivot?.columnValues[idx] != null && sources.has(col.name.toLowerCase());
            return {
              name: col.name,
              label: m?.label || col.name,
              type: m?.type,
              number: (borrowed ? undefined : m?.number) || formats?.[col.name] || undefined,
              x: m?.x,
              y: m?.y,
              align: m?.align,
              border: m?.border,
              like: m?.like,
              hidden: isHidden(col.name),
              frozen: isFrozen(col.name),
              format: m?.format,
              idx,
            };
          })
        : widget.columns.map((col) => ({
            name: col.name,
            label: col.label || col.name,
            type: col.type,
            number: col.number || undefined,
            x: col.x,
            y: col.y,
            align: col.align,
            border: col.border,
            like: col.like,
            hidden: isHidden(col.name),
            frozen: isFrozen(col.name),
            format: col.format,
            idx: resultIndex(effData.columns, col.name),
          }));

    // `like`: adopt the source column's coloring driven by its per-row value,
    // keeping own `number`. Followed transitively (cycle-guarded) to the terminal source.
    const byName = new Map(raw.map((c) => [c.name, c]));
    const likeSource = (col: (typeof raw)[number]) => {
      let src = col.like ? byName.get(col.like) : undefined;
      const seen = new Set([col.name]);
      while (src && src.like && !seen.has(src.name)) {
        seen.add(src.name);
        src = byName.get(src.like);
      }
      // Exited on a cycle (src still points at a `like` column) → no valid source.
      return src?.like ? undefined : src;
    };

    const resolved = raw
      .map((c) => {
        const src = c.like ? likeSource(c) : undefined;
        if (src) {
          return { ...c, format: src.format, colorIdx: src.idx };
        }
        return { ...c, colorIdx: c.idx };
      })
      .filter((c) => !c.hidden);

    // Frozen columns render first, in listed order; not supported on pivots.
    if (pivot) return resolved;
    const frozen = resolved.filter((c) => c.frozen);
    return frozen.length ? [...frozen, ...resolved.filter((c) => !c.frozen)] : resolved;
  }, [widget.columns, widget.pivot, data?.columns, effData?.columns, pivot, pinOverrides, columnGroupsByMember]);

  const columns = useMemo(() => {
    if (pivot || !columnGroups.length) return allColumns;
    const hidden = collapsedColumnNames(columnGroups, groupState);
    return allColumns.filter((column) => !hidden.has(column.name));
  }, [allColumns, columnGroups, groupState, pivot]);

  const groupOutline = useMemo(() => buildColumnGroupOutline(allColumns, columnGroups, groupState), [allColumns, columnGroups, groupState]);
  const collapsedColumnEdges = useMemo(() => {
    const edges = new Map<number, { left: number; right: number }>();
    for (const cell of groupOutline.cells) {
      if (cell.before.length) edges.set(cell.index, { left: cell.before.length, right: edges.get(cell.index)?.right ?? 0 });
      const last = cell.index + cell.span - 1;
      if (cell.after.length) edges.set(last, { left: edges.get(last)?.left ?? 0, right: cell.after.length });
    }
    return edges;
  }, [groupOutline]);
  useLayoutEffect(() => {
    if (focusGroupRef.current == null) return;
    // A toggle moves between a spanning cell and a zero-width boundary marker.
    // Restore focus after that DOM move so Enter can open the same group again.
    const buttons = outlineRootRef.current?.querySelectorAll<HTMLButtonElement>("[data-column-group-id]");
    const button = buttons && Array.from(buttons).find((button) => button.dataset.columnGroupId === focusGroupRef.current);
    if (button) {
      button.setAttribute("data-restoring-group-focus", "");
      button.focus({ preventScroll: true });
      button.removeAttribute("data-restoring-group-focus");
    }
    focusGroupRef.current = null;
  }, [groupState]);

  const togglePin = (name: string) => {
    const pinSource = columnGroupsByMember.get(name)?.summary ?? name;
    const frozenByDefault = !pivot && !!widget.columns?.find((col) => col.name === pinSource)?.frozen;
    setPinOverrides((current) => {
      const pinned = !(current.get(pinSource) ?? frozenByDefault);
      const next = new Map(current);
      if (pinned === frozenByDefault) next.delete(pinSource);
      else next.set(pinSource, pinned);
      return next;
    });
  };

  // Per-column `border: left|right|both` group-border classes, de-duping an
  // adjacent right+left pair into one line (border-separate would draw two).
  // Plain tables only — pivots reject `border` (see validator).
  const borderClasses = useMemo(() => {
    if (pivot) return columns.map(() => "");
    const want = columns.map((c) => ({
      left: c.border === "left" || c.border === "both",
      right: c.border === "right" || c.border === "both",
    }));
    for (let i = 0; i < want.length - 1; i++) {
      if (want[i].right && want[i + 1].left) want[i].right = false;
    }
    return want.map((w) =>
      [w.left ? "border-l-2 border-[var(--dac-border)]" : "", w.right ? "border-r-2 border-[var(--dac-border)]" : ""]
        .filter(Boolean)
        .join(" "),
    );
  }, [columns, pivot]);

  const rows = useMemo(() => effData?.rows ?? [], [effData?.rows]);
  // Parse each sparkline cell once; rendering reuses the points by row.
  const sparklineSeries = useMemo(() => {
    const series = new Map<string, { points: Map<unknown[], SparklinePoint[]>; domain?: readonly [number, number] }>();
    for (const col of columns) {
      if (col.type !== "sparkline") continue;
      const xField = axisField(col.x);
      const yField = axisField(col.y);
      const points = new Map<unknown[], SparklinePoint[]>();
      let min = Infinity;
      let max = -Infinity;
      for (const row of rows) {
        const rowPoints = parseSparklineSeries(row[col.idx], xField, yField);
        points.set(row, rowPoints);
        for (const point of rowPoints) {
          min = Math.min(min, point.y);
          max = Math.max(max, point.y);
        }
      }
      series.set(col.name, { points, domain: Number.isFinite(min) && Number.isFinite(max) ? [min, max] : undefined });
    }
    return series;
  }, [columns, rows]);

  // Frozen columns render first and stick to the left; 0 on pivots.
  const frozenCount = useMemo(() => (pivot ? 0 : columns.filter((c) => c.frozen).length), [columns, pivot]);
  const headerRowRef = useRef<HTMLTableRowElement>(null);
  const [frozenOffsets, setFrozenOffsets] = useState<number[]>([]);
  useLayoutEffect(() => {
    if (!frozenCount) {
      setFrozenOffsets([]);
      return;
    }
    let cancelled = false;
    const recompute = () => {
      const ths = headerRowRef.current?.children;
      if (cancelled || !ths) return;
      const offsets: number[] = [];
      let acc = 0;
      for (let i = 0; i < frozenCount; i++) {
        offsets[i] = acc;
        acc += (ths[i] as HTMLElement)?.getBoundingClientRect().width ?? 0; // no gap, so no seam bleeds
      }
      setFrozenOffsets(offsets);
    };
    recompute();
    // Observe each cell, not the row: a w-full table can reflow (e.g. font load)
    // without the row's box changing.
    const ths = headerRowRef.current?.children;
    let ro: ResizeObserver | undefined;
    if (typeof ResizeObserver !== "undefined" && ths) {
      ro = new ResizeObserver(recompute);
      for (let i = 0; i < ths.length; i++) ro.observe(ths[i]);
    }
    document.fonts?.ready.then(recompute).catch(() => {});
    return () => {
      cancelled = true;
      ro?.disconnect();
    };
  }, [frozenCount, columns, rows]);

  // Sticky position for a frozen cell; its opaque background is class-based (below).
  const frozenStyle = (ci: number, header: boolean): CSSProperties | undefined => {
    if (ci >= frozenCount) return undefined;
    return { position: "sticky", left: frozenOffsets[ci] ?? 0, zIndex: header ? 2 : 1 };
  };
  // Opaque background for a frozen cell that still tracks row hover; a
  // conditional-format colour (inline) still wins.
  const frozenBgClass = (ci: number, striped = false) =>
    ci < frozenCount ? `${striped ? "bg-[var(--dac-stripe)]" : "bg-[var(--dac-background)]"} group-hover:bg-[var(--dac-surface)]` : "";

  const columnWidthStyle = (col: TableColumn): CSSProperties => {
    const width = columnWidths[col.name] ?? autoColumnWidths[col.name];
    if (width == null) return { maxWidth: DEFAULT_MAX_COLUMN_WIDTH, boxSizing: "border-box" };
    return { width, minWidth: width, maxWidth: width, boxSizing: "border-box" };
  };

  const visibleColumnsKey = useMemo(() => JSON.stringify(columns.map((col) => col.name)), [columns]);

  const tableWidthStyle = useMemo<CSSProperties | undefined>(() => {
    const widths = columns.map((col) => columnWidths[col.name] ?? autoColumnWidths[col.name]);
    const resized = columns.some((col) => columnWidths[col.name] != null);
    // Let the browser lay out unmeasured columns; skip the stretch once resized.
    // Expanding a group lays out only the revealed columns, so measured ones keep
    // their widths instead of being stretched to fill the widget again.
    if (!widths.length || widths.some((width) => width == null)) {
      const revealing = columnGroups.length > 0 && widths.some((width) => width != null);
      return resized || revealing ? { tableLayout: "auto" } : { width: "100%", tableLayout: "auto" };
    }
    const total = widths.reduce((sum, width) => sum + (width ?? 0), 0) + columns.length + 1;
    // Untouched tables fill the widget; resized ones follow their column sum.
    // Group toggles also follow the sum so the remaining columns keep their widths.
    const toggled = columnGroups.length > 0 && fillColumns !== visibleColumnsKey;
    return {
      width: resized || toggled ? total : "100%",
      minWidth: total,
      tableLayout: "fixed",
    };
  }, [autoColumnWidths, columns, columnWidths, columnGroups.length, fillColumns, visibleColumnsKey]);

  // Latest user widths for the container observer, which outlives renders.
  const columnWidthsRef = useRef(columnWidths);
  useLayoutEffect(() => {
    columnWidthsRef.current = columnWidths;
  }, [columnWidths]);

  // Latest natural widths for the deferred measurement below.
  const autoColumnWidthsRef = useRef(autoColumnWidths);
  useLayoutEffect(() => {
    autoColumnWidthsRef.current = autoColumnWidths;
  }, [autoColumnWidths]);

  const measureRenderedColumnWidths = useCallback(() => {
    const headerRow = headerRowRef.current;
    const ths = headerRow?.children;
    if (!ths) return;
    const current = autoColumnWidthsRef.current;
    // After a group toggle, measure only newly revealed columns and keep the rest.
    const revealing = columnGroups.length > 0 && columns.some((col) => current[col.name] != null);
    const widths: Record<string, number> = {};
    readHeadersAtRest(headerRow, () => {
      columns.forEach((col, index) => {
        if (revealing && current[col.name] != null) return;
        const th = ths[index] as HTMLElement | undefined;
        // Floor so the frozen sum never exceeds the width it was measured in.
        let width = Math.floor(th?.getBoundingClientRect().width || MIN_COLUMN_WIDTH);
        if (th) width = Math.max(width, headerContentWidth(th));
        if (revealing && th) {
          // Intrinsic table sizing can round a currency cell below its text
          // width. Measure the actual text before fixing a newly revealed
          // column's width.
          const body = th.closest("table")?.tBodies[0];
          if (body) {
            for (const row of body.rows) {
              const value = row.cells[index]?.querySelector<HTMLElement>("[data-column-value]");
              if (!value) continue;
              const style = getComputedStyle(value);
              width = Math.max(width, Math.min(DEFAULT_MAX_COLUMN_WIDTH, Math.ceil(textWidth(value) + parseFloat(style.paddingLeft) + parseFloat(style.paddingRight))));
            }
          }
        }
        widths[col.name] = Math.max(
          MIN_COLUMN_WIDTH,
          width,
        );
      });
    });
    if (!revealing) {
      setFillColumns(JSON.stringify(columns.map((col) => col.name)));
      setAutoColumnWidths(widths);
    } else if (Object.keys(widths).length) {
      // Retain hidden detail widths so expanding restores the measured layout.
      setAutoColumnWidths((latest) => ({ ...widths, ...latest }));
    }
  }, [columns, columnGroups.length]);

  useLayoutEffect(() => {
    let cancelled = false;
    let measureFrame = 0;
    const measure = () => {
      if (!cancelled) measureFrame = window.requestAnimationFrame(measureRenderedColumnWidths);
    };
    // Grouped tables keep their widths through toggles, so measure with the final fonts.
    if (columnGroups.length && document.fonts) document.fonts.ready.then(measure, measure);
    else measure();
    return () => {
      cancelled = true;
      window.cancelAnimationFrame(measureFrame);
    };
  }, [measureRenderedColumnWidths, effData?.rows, columnGroups.length]);

  // Recalculate natural widths on data/configuration changes, but keep them
  // through group toggles (which change only the visible columns).
  useLayoutEffect(() => {
    setAutoColumnWidths({});
    setColumnMaxWidths({});
  }, [allColumns, effData?.rows]);

  // Marks a table whose rows overflow, so only it stops overscroll (dac.css).
  const scrollAreaRef = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const area = scrollAreaRef.current;
    if (!area || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => area.toggleAttribute("data-overflowing", area.scrollHeight > area.clientHeight));
    observer.observe(area);
    observer.observe(area.firstElementChild ?? area);
    return () => observer.disconnect();
  }, [columns.length]);

  useLayoutEffect(() => {
    // Observe the always-mounted wrapper so width changes while every group is
    // collapsed still trigger a fresh measurement once columns return.
    const container = outlineRootRef.current;
    if (!container || typeof ResizeObserver === "undefined") return;

    let containerWidth = container.getBoundingClientRect().width;
    let clearFrame = 0;
    let measureFrame = 0;
    const observer = new ResizeObserver(([entry]) => {
      const nextWidth = entry?.contentRect.width ?? container.getBoundingClientRect().width;
      if (Math.abs(nextWidth - containerWidth) < 0.5) return;
      containerWidth = nextWidth;
      if (resizeRef.current) {
        pendingRemeasureRef.current = remeasure;
        return;
      }
      remeasure();
    });
    const remeasure = () => {
      // Resized tables don't depend on the container width.
      if (columns.some((col) => columnWidthsRef.current[col.name] != null)) return;
      window.cancelAnimationFrame(clearFrame);
      window.cancelAnimationFrame(measureFrame);
      clearFrame = window.requestAnimationFrame(() => {
        setAutoColumnWidths({});
        setColumnMaxWidths({});
        measureFrame = window.requestAnimationFrame(measureRenderedColumnWidths);
      });
    };
    observer.observe(container);
    return () => {
      observer.disconnect();
      pendingRemeasureRef.current = null;
      window.cancelAnimationFrame(clearFrame);
      window.cancelAnimationFrame(measureFrame);
    };
  }, [columns, measureRenderedColumnWidths]);

  const measureColumnMaxWidth = (col: TableColumn, index: number) => {
    if (columnMaxWidths[col.name] != null) return columnMaxWidths[col.name];
    // Keep wide auto widths reachable (32px covers the cell's padding).
    let maxWidth = Math.max(
      DEFAULT_MAX_COLUMN_WIDTH,
      autoColumnWidths[col.name] ?? MIN_COLUMN_WIDTH,
    );
    const table = headerRowRef.current?.closest("table");
    const sample = table?.tBodies[0]?.rows[0]?.cells[index]?.querySelector<HTMLElement>("[data-column-value]");
    try {
      const context = document.createElement("canvas").getContext("2d");
      if (context && sample) {
        context.font = window.getComputedStyle(sample).font;
        for (const row of sortedRows) {
          const raw = col.idx >= 0 ? row[col.idx] : null;
          const value = formatCell(raw, col.number, numberFormatters.get(col.name));
          maxWidth = Math.max(maxWidth, Math.ceil(context.measureText(String(value ?? "")).width) + 32);
        }
      }
    } catch { /* keep the default maximum */ }
    return maxWidth;
  };

  const startColumnResize = (col: TableColumn, event: ReactPointerEvent<HTMLSpanElement>) => {
    const th = event.currentTarget.closest("th");
    if (!th) return;
    event.preventDefault();
    event.stopPropagation();
    const index = columns.findIndex((column) => column.name === col.name);
    const renderedWidth = Math.max(MIN_COLUMN_WIDTH, Math.round(th.getBoundingClientRect().width));
    const maxWidth = Math.max(measureColumnMaxWidth(col, index), renderedWidth);
    setColumnMaxWidths((current) => ({ ...current, [col.name]: maxWidth }));
    // Record a user width only once the pointer moves.
    const startWidth = Math.min(maxWidth, renderedWidth);
    resizeRef.current = { name: col.name, startX: event.clientX, startWidth, maxWidth };
    event.currentTarget.setPointerCapture(event.pointerId);
  };

  const moveColumnResize = (event: ReactPointerEvent<HTMLSpanElement>) => {
    const resize = resizeRef.current;
    if (!resize) return;
    if (event.clientX === resize.startX && columnWidths[resize.name] == null) return;
    const width = Math.min(resize.maxWidth, Math.max(MIN_COLUMN_WIDTH, Math.round(resize.startWidth + event.clientX - resize.startX)));
    setColumnWidths((current) => ({ ...current, [resize.name]: width }));
  };

  const finishColumnResize = (event: ReactPointerEvent<HTMLSpanElement>) => {
    if (!resizeRef.current) return;
    resizeRef.current = null;
    if (event.currentTarget.hasPointerCapture(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
    const remeasure = pendingRemeasureRef.current;
    pendingRemeasureRef.current = null;
    remeasure?.();
  };

  const resetColumnWidth = (name: string, index: number) => {
    setColumnWidths((current) => {
      const next = { ...current };
      delete next[name];
      return next;
    });
    // Last resized column: redistribute every column across the widget.
    if (columns.every((col) => col.name === name || columnWidths[col.name] == null)) {
      setAutoColumnWidths({});
      setColumnMaxWidths({});
      window.requestAnimationFrame(measureRenderedColumnWidths);
      return;
    }
    setAutoColumnWidths((current) => {
      const next = { ...current };
      delete next[name];
      return next;
    });
    window.requestAnimationFrame(() => {
      const headerRow = headerRowRef.current;
      const th = headerRow?.children[index];
      if (!th) return;
      const width = Math.max(
        MIN_COLUMN_WIDTH,
        readHeadersAtRest(headerRow, () => Math.max(Math.floor(th.getBoundingClientRect().width || MIN_COLUMN_WIDTH), headerContentWidth(th))),
      );
      setAutoColumnWidths((current) => ({ ...current, [name]: width }));
    });
  };

  const resizeColumnWithKeyboard = (col: TableColumn, index: number, event: ReactKeyboardEvent<HTMLSpanElement>) => {
    if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
    event.preventDefault();
    event.stopPropagation();
    const current = columnWidths[col.name] ?? autoColumnWidths[col.name] ?? DEFAULT_MAX_COLUMN_WIDTH;
    const maxWidth = Math.max(measureColumnMaxWidth(col, index), current);
    setColumnMaxWidths((current) => ({ ...current, [col.name]: maxWidth }));
    const width = event.key === "Home"
      ? MIN_COLUMN_WIDTH
      : event.key === "End"
        ? maxWidth
        : Math.min(maxWidth, Math.max(MIN_COLUMN_WIDTH, current + (event.key === "ArrowRight" ? 10 : -10)));
    setColumnWidths((widths) => ({ ...widths, [col.name]: width }));
  };

  const copyCell = (value: unknown, key: string) => {
    if (value == null) return;
    navigator.clipboard?.writeText(String(value)).then(() => {
      setCopiedCellKey(key);
      if (copiedCellTimerRef.current != null) window.clearTimeout(copiedCellTimerRef.current);
      copiedCellTimerRef.current = window.setTimeout(() => setCopiedCellKey(null), 1200);
    }).catch(() => {});
  };

  const updateCellTooltip = (cell: HTMLElement, value: unknown) => {
    if (cell.scrollWidth > cell.clientWidth && value != null) cell.title = String(value);
    else cell.removeAttribute("title");
  };

  // Defer cell clicks so a double-click copies without also changing filters.
  const pendingSelectRef = useRef<{ timer: number; run: () => void } | null>(null);
  const cancelPendingSelect = () => {
    if (pendingSelectRef.current) window.clearTimeout(pendingSelectRef.current.timer);
    pendingSelectRef.current = null;
  };
  // Deferred clicks resolve against the latest filter values, not those at click time.
  const interactionsRef = useRef(interactions);
  useEffect(() => { interactionsRef.current = interactions; }, [interactions]);
  // A quick click on another cell applies the earlier one instead of dropping it.
  const flushPendingSelect = () => {
    const pending = pendingSelectRef.current;
    cancelPendingSelect();
    pending?.run();
    return !!pending;
  };

  useEffect(() => () => {
    if (copiedCellTimerRef.current != null) window.clearTimeout(copiedCellTimerRef.current);
    if (pendingSelectRef.current) window.clearTimeout(pendingSelectRef.current.timer);
  }, []);
  // Acting outside the table (a reset, the filter bar, another widget) drops a pending click,
  // so the later action wins. Applying it instead would start a refetch that blocks that action.
  useEffect(() => {
    const cancelOutside = (event: Event) => {
      const pending = pendingSelectRef.current;
      if (!pending || outlineRootRef.current?.contains(event.target as Node)) return;
      if (event instanceof KeyboardEvent && event.key !== "Enter" && event.key !== " ") return;
      window.clearTimeout(pending.timer);
      pendingSelectRef.current = null;
    };
    document.addEventListener("pointerdown", cancelOutside, true);
    document.addEventListener("keydown", cancelOutside, true);
    return () => {
      document.removeEventListener("pointerdown", cancelOutside, true);
      document.removeEventListener("keydown", cancelOutside, true);
    };
  }, []);

  // All data columns by name → index, so cross-column rules can reference any
  // column (even ones not shown).
  const dataIndex = useMemo(() => {
    const m = new Map<string, number>();
    effData?.columns.forEach((c, i) => m.set(c.name, i));
    return m;
  }, [effData?.columns]);

  const sortedRows = useMemo(() => {
    // A pivot keeps its own order (row order carries subtotal/total structure and
    // per-row gradient scales); never apply a leftover sort from a prior table.
    if (pivot || !sort || rows.length === 0) return rows;

    const col = allColumns.find((c) => c.name === sort.column);
    if (!col || col.idx < 0 || col.type === "sparkline") return rows;

    return sortRows(rows, col.idx, sort.direction, col.number != null);
  }, [pivot, allColumns, rows, sort]);

  // Resolve gradient scales per column against the full (unsorted) value range,
  // one entry per layer (null for non-gradient layers) so cell colors stay stable
  // regardless of the active sort.
  const scales = useMemo(() => {
    const map = new Map<string, (ResolvedScale | null)[]>();
    for (const col of columns) {
      if (!col.format || col.colorIdx < 0) continue;
      const values: number[] = [];
      for (const row of rows) {
        const n = toNumber(row[col.colorIdx]);
        if (n !== null) values.push(n);
      }
      map.set(
        col.name,
        col.format.map((layer) => (isGradient(layer) ? resolveScale(layer, values, tokens) : null)),
      );
    }
    return map;
  }, [columns, rows, tokens]);

  // Build each column's formatter once.
  const numberFormatters = useMemo(() => {
    const m = new Map<string, (val: unknown) => string>();
    for (const col of columns) {
      const format = col.number;
      // Legacy shorthands keep formatCell's rendering, also on generated pivot columns.
      const formatter = format === "currency" || format === "number"
        ? (val: unknown) => formatCell(val, format)
        : buildTableNumberFormatter(format, col.name);
      if (formatter) m.set(col.name, formatter);
    }
    return m;
  }, [columns]);

  // Per pivot value: its `format` layers plus, per gradient layer, the resolved
  // scale(s). A layer's `scaleBy` picks the domain: 'all' (default, one scale over
  // the whole grid), 'row' (per row), or 'column' (per leaf column).
  const pivotValueFormats = useMemo(() => {
    if (!pivot) return null;
    const values = widget.pivot?.values ?? [];
    type LayerScales =
      | { by: "all"; scale: ResolvedScale | null }
      | { by: "row" | "column"; m: Record<number, ResolvedScale | null> }
      | null;
    const out = new Map<number, { format: FormatLayer[]; layerScales: LayerScales[] }>();
    const mapScales = (layer: FormatLayer, groups: Record<number, number[]>) => {
      const m: Record<number, ResolvedScale | null> = {};
      for (const k in groups) m[k] = resolveScale(layer, groups[k], tokens);
      return m;
    };
    values.forEach((v, vi) => {
      const fmt = Array.isArray(v.format) ? v.format : null;
      if (!fmt || !fmt.length) return;
      const all: number[] = [];
      const byRow: Record<number, number[]> = {};
      const byCol: Record<number, number[]> = {};
      pivot.rows.forEach((row, r) => {
        if (pivot.rowKinds[r] && pivot.rowKinds[r] !== "leaf") return;
        row.forEach((cell, c) => {
          if (pivot.columnKinds[c] !== "leaf" || pivot.columnValues[c] !== vi) return;
          const n = toNumber(cell);
          if (n === null) return;
          all.push(n);
          (byRow[r] ??= []).push(n);
          (byCol[c] ??= []).push(n);
        });
      });
      const layerScales: LayerScales[] = fmt.map((layer) => {
        if (!isGradient(layer)) return null;
        if (layer.scaleBy === "row") return { by: "row", m: mapScales(layer, byRow) };
        if (layer.scaleBy === "column") return { by: "column", m: mapScales(layer, byCol) };
        return { by: "all", scale: resolveScale(layer, all, tokens) };
      });
      out.set(vi, { format: fmt, layerScales });
    });
    return out;
  }, [pivot, widget.pivot, tokens]);

  if (!rows.length && !grandTotalValues) {
    return <div className="text-[var(--dac-text-muted)] text-xs py-4 text-center">No data</div>;
  }

  const handleHeaderClick = (columnName: string) => {
    if (pivot) return; // pivots use their own order; sort would break rowKinds alignment
    setSort((current) => nextSortState(current, columnName));
  };

  // Structural total emphasis for pivots (never label-based, so data named
  // "… Total" isn't mistaken for a total).
  const colIsTotal = (idx: number) => pivot?.columnKinds[idx] === "grandtotal";
  const rowKind = (i: number) => pivot?.rowKinds[i];

  // Apply a pivot value's `format` layers (first match wins) to its leaf cells.
  const pivotCellStyle = (rIdx: number, dataIdx: number, value: unknown): CSSProperties | undefined => {
    if (!pivotValueFormats || !pivot) return undefined;
    if (pivot.columnKinds[dataIdx] !== "leaf") return undefined;
    const rk = pivot.rowKinds[rIdx];
    if (rk && rk !== "leaf") return undefined;
    const vi = pivot.columnValues[dataIdx];
    const entry = vi == null ? undefined : pivotValueFormats.get(vi);
    if (!entry) return undefined;
    const scales = entry.layerScales.map((ls) => {
      if (!ls) return null;
      if (ls.by === "all") return ls.scale;
      return ls.m[ls.by === "row" ? rIdx : dataIdx] ?? null;
    });
    const style = cellStyle(entry.format, scales, value, tokens, () => undefined);
    return Object.keys(style).length ? style : undefined;
  };

  const renderGroupToggle = (group: (typeof columnGroups)[number], collapsed: boolean) => (
    <ColumnGroupToggle
      groupId={group.id}
      name={group.name}
      columnLabel={widget.columns?.find((column) => column.name === group.summary)?.label || group.summary}
      columnLabels={group.columns.map((name) => widget.columns?.find((column) => column.name === name)?.label || name)}
      collapsed={collapsed}
      onToggle={() => toggleColumnGroup(group.id, collapsed)}
    />
  );
  const renderCollapsedStack = (index: number) => {
    const edges = collapsedColumnEdges.get(index);
    if (!edges || pivot) return null;
    return (["left", "right"] as const).map((side) => edges[side] > 0 && (
      <span
        key={side}
        aria-hidden="true"
        className="pointer-events-none absolute inset-y-0"
        style={{ [side]: 0, width: 2, background: "var(--dac-border)", boxShadow: `${side === "right" ? "-1px" : "1px"} 0 2px color-mix(in srgb, var(--dac-text-muted) 20%, transparent)` }}
      />
    ));
  };
  // Pivot subtotal and grand-total rows are not counted, like a plain table's total row.
  const rowCount = pivot ? pivot.rowKinds.filter((kind) => kind === "leaf").length : sortedRows.length;
  const trailingGroups = !pivot ? groupOutline.cells[groupOutline.cells.length - 1]?.after ?? [] : [];
  // 14px toggles with 6px gaps; the control starts 7px inside the table's right edge.
  const trailingGroupsWidth = trailingGroups.length * 20 - 6;
  // Row-level cross-filter state, computed once per table row and shared by its cells.
  const crossRow = (dimensions: Record<string, unknown>, wholeRow: boolean, current = interactions) => {
    const present = current.filter((binding) => Object.prototype.hasOwnProperty.call(dimensions, binding.field));
    const candidates = present.filter((binding) => binding.accepts(dimensions[binding.field]));
    // Row matching applies to plain table rows only; pivot cells keep their per-cell check.
    // Active filters this row cannot satisfy (e.g. a null value).
    const unusable = wholeRow ? present.filter((binding) => binding.active && !candidates.includes(binding)) : [];
    // Aliases are alternatives for the same filter; distinct active filters must all match.
    // Keep this independent of the clicked column's priority when applying a selection.
    // Mapped columns missing from the row (e.g. in a hidden group) cannot block it.
    const rowMatches = wholeRow && present.every((binding) => !binding.active || candidates.some((other) =>
      other.filter.name === binding.filter.name && other.isSelected(dimensions[other.field])));
    return { candidates, unusable, rowMatches };
  };
  const crossSelection = (dimensions: Record<string, unknown>, clickedField?: string, current = interactions, row?: ReturnType<typeof crossRow>) => {
    // Skip row work for unmapped cells; tables render this per cell.
    if (clickedField !== undefined && !current.some((binding) => binding.field === clickedField)) return undefined;
    const { candidates, unusable, rowMatches } = row ?? crossRow(dimensions, clickedField !== undefined, current);
    // Plain cells initiate a row selection only through their own usable mapping.
    const own = clickedField === undefined ? candidates : candidates.filter((binding) => binding.field === clickedField);
    if (!own.length) return undefined;
    // If aliases share a filter, prefer the clicked column over the row's first alias.
    const prioritized = candidates.filter((binding) => clickedField === undefined || binding.field === clickedField ||
      !own.some((other) => other.filter.name === binding.filter.name));
    // Among remaining aliases, keep one that is already selected so a pressed cell undoes instead of swapping values.
    const bindings = prioritized.filter((binding) => {
      const same = prioritized.filter((other) => other.filter.name === binding.filter.name);
      return (same.find((other) => other.isSelected(dimensions[other.field])) ?? same[0]) === binding;
    });
    if (!bindings.length) return undefined;
    // An active filter this row cannot satisfy means the row is not a match.
    const blocked = unusable.some((binding) => !bindings.some((other) => other.filter.name === binding.filter.name));
    const selected = !blocked && bindings.every((binding) => binding.isSelected(dimensions[binding.field]));
    // Pivot cells are pressed only when all of their values are selected.
    const highlighted = clickedField === undefined ? selected
      : rowMatches && own.some((binding) => binding.active && binding.isSelected(dimensions[binding.field]));
    return {
      ready: bindings.every((binding) => binding.ready),
      selected: highlighted,
      isSource: bindings.some((binding) => binding.isSource),
      label: bindings.map((binding) => `${binding.filter.name}: ${String(dimensions[binding.field])}`).join(", "),
      select: (confirmed = false) => {
        if (!bindings.every((binding) => confirmed ? binding.accepts(dimensions[binding.field]) : binding.canSelect(dimensions[binding.field]))) return;
        for (const binding of bindings) {
          if (selected || !binding.isSelected(dimensions[binding.field])) binding.select(dimensions[binding.field], confirmed);
        }
      },
    };
  };
  // Deferred runs re-resolve against the latest filter values; readiness was checked at click time.
  const scheduleSelect = (dimensions: Record<string, unknown>, delay: number, clickedField?: string) => {
    const run = () => crossSelection(dimensions, clickedField, interactionsRef.current)?.select(true);
    pendingSelectRef.current = { run, timer: window.setTimeout(() => {
      pendingSelectRef.current = null;
      run();
    }, delay) };
  };
  // Headers and keys select at once, but after a pending click has rendered, so the last action wins.
  const selectNow = (dimensions: Record<string, unknown>, clickedField?: string) => {
    const flushed = flushPendingSelect();
    const selection = crossSelection(dimensions, clickedField);
    if (!flushed) selection?.select();
    else if (selection?.ready) scheduleSelect(dimensions, 0, clickedField);
  };

  const grandTotalLabelColumn = grandTotalValues && columns.find((column) => !grandTotalValues.has(column.name.toLowerCase()));
  const grandTotalRow = grandTotalValues && (
    <tr aria-label={grandTotalLabel}>
      {columns.map((col, ci) => (
        <td
          key={col.name}
          className={`font-bold ${col.number != null ? "tabular-nums text-[12px]" : ""} ${alignClasses(col.align, col.number != null).text} ${borderClasses[ci]}`}
          style={{
            ...columnWidthStyle(col), ...frozenStyle(ci, false),
            ...(grandTotalTop
              ? { borderBottom: "1px solid var(--dac-border)" }
              : { position: "sticky", bottom: 0, zIndex: ci < frozenCount ? 4 : 3, borderTop: "1px solid var(--dac-border)" }),
            backgroundColor: grandTotalOptions.color ?? "var(--dac-surface)",
            fontFamily: col.number != null ? '"Geist Mono", monospace' : undefined,
          }}
        >
          <div className="box-border w-full overflow-hidden whitespace-nowrap text-ellipsis px-4 py-1.5" style={columnWidthStyle(col)}>
            {col === grandTotalLabelColumn ? grandTotalLabel : col.type === "sparkline" && !pivot ? (
              <SparklineCell
                points={sumSparklineSeries(grandTotalValues.get(col.name.toLowerCase()), axisField(col.x), axisField(col.y))}
                beginAtZero={col.y?.beginAtZero}
                formatX={buildAxisFormatter(col.x, String)}
                formatY={buildAxisFormatter(col.y, (value) => formatCell(value, col.number, numberFormatters.get(col.name)))}
              />
            ) : grandTotalValues.get(col.name.toLowerCase()) != null
              ? formatCell(grandTotalValues.get(col.name.toLowerCase()), col.number, numberFormatters.get(col.name)) : ""}
          </div>
        </td>
      ))}
    </tr>
  );

  return (
    <div ref={outlineRootRef} className="flex w-full min-w-0 max-w-full min-h-0 flex-col flex-1" onContextMenuCapture={cancelPendingSelect}>
      {!pivot && !columns.length && groupOutline.hidden.length > 0 && (
        <div role="group" aria-label="Column groups" data-dac-export-control className="flex min-h-[26px] items-start gap-1.5 overflow-x-auto px-2 py-1">
          {groupOutline.hidden.map((group) => (
            <div key={group.id} className="shrink-0">
              {renderGroupToggle(group, true)}
            </div>
          ))}
        </div>
      )}
      {columns.length > 0 && <div ref={scrollAreaRef} data-dac-table-scroll className="w-full min-w-0 max-w-full min-h-0 whitespace-nowrap overflow-auto" style={{ maxHeight: tableHeight, paddingRight: trailingGroups.length ? trailingGroupsWidth - 7 : undefined }}>
      <table
        className="inline-table min-w-max align-top text-[13px] border-separate [border-spacing:1px_1px]"
        style={tableWidthStyle}
      >
        {!pivot && columnGroups.length > 0 && (
          <colgroup>
            {columns.map((column) => <col key={column.name} style={columnWidthStyle(column)} />)}
          </colgroup>
        )}
        {/* The header sticks while rows scroll; a top-pinned total sits under it and sticks with it. */}
        <thead style={{ position: "sticky", top: 0, zIndex: 5 }}>
          {!pivot && columnGroups.length > 0 && (
            <tr aria-label="Column groups" data-dac-export-control>
              {groupOutline.cells.map((cell, outlineIndex) => {
                const precedingControls = groupOutline.cells[outlineIndex - 1]?.after.length ?? 0;
                const leadingControls = cell.before.length || precedingControls;
                // Leave room for the neighboring + buttons before drawing this group's bracket.
                const bracketLeft = 8 + leadingControls * 20;
                const bracketRight = cell.after.length ? 24 : 8;
                return (
                  <td
                    key={cell.key}
                    colSpan={cell.span}
                    className="pointer-events-none relative overflow-visible p-0"
                    style={{ height: groupOutline.height, ...frozenStyle(cell.index, true), zIndex: cell.index < frozenCount ? frozenCount - cell.index + 20 : undefined, background: "var(--dac-background)" }}
                  >
                    {cell.group && (
                      <>
                        <span aria-hidden="true" className="pointer-events-none absolute top-[11px] bottom-1.5 border-x border-t border-[var(--dac-border)]" style={{ left: bracketLeft, right: bracketRight }} />
                        <div className="absolute top-1 z-10 -translate-x-1/2" style={{ left: `calc(50% + ${(bracketLeft - bracketRight) / 2}px)` }}>
                          {renderGroupToggle(cell.group, false)}
                        </div>
                      </>
                    )}
                    {cell.before.length > 0 && (
                      <div className="pointer-events-none absolute inset-y-0 left-2">
                        <span aria-hidden="true" className="absolute bottom-0 top-[18px] border-l border-[var(--dac-border)]" />
                        <div className="absolute -left-[7px] top-1 z-10 flex w-max gap-1.5">
                          {cell.before.map((group) => <div key={group.id}>{renderGroupToggle(group, true)}</div>)}
                        </div>
                      </div>
                    )}
                    {cell.after.length > 0 && cell.index + cell.span < columns.length && (
                      <div className="pointer-events-none absolute inset-y-0" style={{ right: -0.5 }}>
                        <span aria-hidden="true" className="absolute bottom-0 top-[18px] border-l border-[var(--dac-border)]" />
                        <div className="absolute -left-[7px] top-1 z-10 flex w-max gap-1.5">
                          {cell.after.map((group) => <div key={group.id}>{renderGroupToggle(group, true)}</div>)}
                        </div>
                      </div>
                    )}
                  </td>
                );
              })}
            </tr>
          )}
          <tr ref={headerRowRef} className="bg-[var(--dac-surface)]">
            {columns.map((col, ci) => {
              const numeric = col.number != null;
              const sortable = !pivot && col.type !== "sparkline";
              const active = sortable && sort?.column === col.name;
              const alignCls = alignClasses(col.align, numeric);
              const pinAction = col.frozen ? "Unfreeze" : "Freeze";
              const collapsedEdges = !pivot ? collapsedColumnEdges.get(ci) : undefined;
              const collapsedCount = collapsedEdges ? collapsedEdges.left + collapsedEdges.right : undefined;
              const pinGroup = !pivot ? columnGroupsByMember.get(col.name) : undefined;
              const pinnable = !pinGroup || pinGroup.summary === col.name;
              const pinTarget = pinGroup ? `${pinGroup.name} column group for ${col.label}` : `${col.label} column`;
              const headerDimensions = pivot ? pivot.columnDimensions[col.idx] ?? {} : undefined;
              const selection = headerDimensions && crossSelection(headerDimensions);
              return (
                <th
                  key={col.name}
                  aria-sort={
                    active
                      ? sort!.direction === "asc"
                        ? "ascending"
                        : "descending"
                      : "none"
                  }
                  scope="col"
                  data-collapsed-groups={collapsedCount}
                  className={`group/header relative align-bottom py-0 px-0 whitespace-nowrap overflow-hidden ${alignCls.text} ${ci < frozenCount ? "bg-[var(--dac-surface)]" : ""} ${borderClasses[ci]}`}
                  style={{ ...columnWidthStyle(col), ...frozenStyle(ci, true) }}
                >
                  <button
                    type="button"
                    onClick={selection && headerDimensions ? () => selectNow(headerDimensions) : sortable ? () => handleHeaderClick(col.name) : undefined}
                    aria-label={selection ? `${col.label}, filter ${selection.label}` : undefined}
                    aria-pressed={selection ? selection.selected : undefined}
                    aria-disabled={selection && !selection.ready ? true : undefined}
                    className={`group w-full min-w-0 min-h-8 flex items-center gap-1 py-2 pl-4 ${pivot || !pinnable ? "pr-4" : col.frozen ? "pr-10" : "pr-10 [@media(hover:hover)]:pr-4 group-hover/header:pr-10 group-has-[:focus-visible]/header:pr-10 [@media(hover:hover)]:in-data-measuring:!pr-4"} text-[10px] font-semibold uppercase tracking-wider text-[var(--dac-text-muted)] hover:text-[var(--dac-text-primary)] transition-colors duration-75 border-0 bg-transparent ${alignCls.justify} ${active || (selection?.isSource && selection.selected) ? "text-[var(--dac-text-primary)]" : ""} ${sortable || selection?.ready ? "cursor-pointer" : "cursor-default"} ${colIsTotal(col.idx) ? "!font-bold" : ""}`}
                    style={columnWidthStyle(col)}
                  >
                    <span
                      data-column-label
                      className="min-w-0 truncate"
                      onMouseEnter={(event) => updateCellTooltip(event.currentTarget, col.label)}
                    >
                      {col.label}
                    </span>
                    {sortable && <SortIndicator direction={active ? sort!.direction : null} />}
                  </button>
                  {renderCollapsedStack(ci)}
                  {!pivot && (
                    <>
                      {pinnable && <button
                        type="button"
                        onClick={() => togglePin(col.name)}
                        title={`${pinAction} ${pinTarget}`}
                        aria-label={`${pinAction} ${pinTarget}`}
                        aria-pressed={col.frozen}
                        className={`absolute right-3 top-1/2 z-20 -translate-y-1/2 transition-opacity ${
                          col.frozen
                            ? "text-[var(--dac-accent)]"
                            : "text-[var(--dac-text-muted)] opacity-100 [@media(hover:hover)]:opacity-0 group-hover/header:opacity-100 group-has-[:focus-visible]/header:opacity-100 hover:text-[var(--dac-text-primary)]"
                        }`}
                      >
                        <PinIcon />
                      </button>}
                      <span
                        role="separator"
                        tabIndex={0}
                        aria-orientation="vertical"
                        aria-label={`Resize ${col.label} column`}
                        aria-valuemin={MIN_COLUMN_WIDTH}
                        aria-valuemax={columnMaxWidths[col.name] ?? Math.max(DEFAULT_MAX_COLUMN_WIDTH, autoColumnWidths[col.name] ?? 0)}
                        aria-valuenow={columnWidths[col.name] ?? autoColumnWidths[col.name] ?? DEFAULT_MAX_COLUMN_WIDTH}
                        className="absolute inset-y-0 right-0 z-10 w-3 cursor-col-resize touch-none opacity-0 hover:opacity-100 focus:opacity-100 after:absolute after:inset-y-1 after:right-0 after:w-0.5 after:rounded-full after:bg-[var(--dac-accent)]"
                        onPointerDown={(event) => startColumnResize(col, event)}
                        onPointerMove={moveColumnResize}
                        onPointerUp={finishColumnResize}
                        onPointerCancel={finishColumnResize}
                        onLostPointerCapture={finishColumnResize}
                        onDoubleClick={(event) => {
                          event.stopPropagation();
                          resetColumnWidth(col.name, ci);
                        }}
                        onKeyDown={(event) => resizeColumnWithKeyboard(col, ci, event)}
                        onClick={(event) => event.stopPropagation()}
                      />
                    </>
                  )}
                </th>
              );
            })}
          </tr>
          {grandTotalTop && grandTotalRow}
        </thead>
        <tbody>
          {sortedRows.map((row, i) => {
            const kind = rowKind(i);
            const totalRow = kind === "grandtotal";
            const subtotalRow = kind === "subtotal";
            const stripedRow = widget.striped && !kind?.endsWith("total") && i % 2 === 1;
            // A stripe color is a row class, so the hover color still replaces it.
            const colorStripe = stripedRow && !!stripeColor;
            // Without mappings no cell is selectable, so skip the per-row work.
            const rowDimensions = pivot || !interactions.length ? undefined : Object.fromEntries(
              allColumns.map((column) => [column.name, column.idx >= 0 ? row[column.idx] : null]),
            );
            const rowCross = rowDimensions && crossRow(rowDimensions, true);
            return (
            <tr
              key={i}
              className={`group transition-colors duration-75 ${totalRow ? "bg-[var(--dac-surface)]" : subtotalRow ? "bg-[var(--dac-surface)]/60" : `${colorStripe ? "bg-[var(--dac-stripe)] " : ""}hover:bg-[var(--dac-surface)]`}`}
              style={colorStripe ? ({ "--dac-stripe": stripeColor } as CSSProperties) : undefined}
            >
              {columns.map((col, ci) => {
                const numeric = col.number != null;
                const alignCls = alignClasses(col.align, numeric);
                const raw = col.idx >= 0 ? row[col.idx] : null; // displayed value (own column)
                const style: CSSProperties = numeric ? { fontFamily: '"Geist Mono", monospace' } : {};
                if (pivot) {
                  // Pivots colour by each value's own gradient; no per-column CF.
                  const hm = pivotCellStyle(i, col.idx, raw);
                  if (hm) Object.assign(style, hm);
                } else if (col.format) {
                  const lookup = (name: string) => {
                    const idx = dataIndex.get(name);
                    return idx === undefined ? undefined : row[idx];
                  };
                  // Coloring reads the color-source column (own, or `like` source).
                  const colorRaw = col.colorIdx >= 0 ? row[col.colorIdx] : null;
                  Object.assign(style, cellStyle(col.format, scales.get(col.name) ?? [], colorRaw, tokens, lookup));
                }
                // Sticky position merges under conditional-format style so the cell colour wins.
                const frozen = frozenStyle(ci, false);
                const tdStyle = { ...columnWidthStyle(col), ...frozen, ...style };
                // The default shade sits over the cell's own color, so formatted cells stripe too.
                if (stripedRow && !stripeColor) tdStyle.boxShadow = "inset 0 0 0 9999px color-mix(in srgb, var(--dac-text-muted) 10%, transparent)";
                const displayValue = formatCell(raw, col.number, numberFormatters.get(col.name));
                // Stay focusable while a refetch is pending so keyboard focus is kept.
                const dimensions = pivot ? pivotCellDimensions(pivot, i, col.idx) : rowDimensions ?? NO_DIMENSIONS;
                const clickedField = pivot ? undefined : col.name;
                const selectable = crossSelection(dimensions, clickedField, interactions, rowCross);
                return (
                  <td
                    key={col.name}
                    className={`relative whitespace-nowrap align-middle rounded-none ${alignCls.text} ${
                      numeric ? "tabular-nums text-[12px]" : ""
                    } ${totalRow || colIsTotal(col.idx) ? "font-bold" : ""} ${frozenBgClass(ci, colorStripe)} ${borderClasses[ci]}`}
                    style={tdStyle}
                  >
                    <div
                      data-column-value={col.type === undefined || col.type === "text" ? "" : undefined}
                      className={`relative box-border w-full min-w-0 py-1.5 px-4 whitespace-nowrap overflow-hidden text-ellipsis ${selectable?.ready ? "cursor-pointer" : ""} ${selectable?.isSource && selectable.selected ? "font-semibold" : ""}`}
                      onClick={selectable ? (event) => {
                        // Double-clicks copy and drags select text; neither should filter.
                        if (event.detail > 1 || window.getSelection()?.isCollapsed === false) {
                          cancelPendingSelect();
                          return;
                        }
                        flushPendingSelect();
                        // Readiness is checked now: a flushed click may start a refetch before this one runs.
                        if (selectable.ready) scheduleSelect(dimensions, 250, clickedField);
                      } : undefined}
                      role={selectable ? "button" : undefined}
                      tabIndex={selectable ? 0 : undefined}
                      aria-disabled={selectable && !selectable.ready ? true : undefined}
                      aria-pressed={selectable ? selectable.selected : undefined}
                      aria-label={selectable ? `${displayValue}, filter ${selectable.label}` : undefined}
                      onKeyDown={selectable ? (event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          selectNow(dimensions, clickedField);
                        }
                      } : undefined}
                      style={columnWidthStyle(col)}
                      onMouseEnter={(event) => (col.type === undefined || col.type === "text") && updateCellTooltip(event.currentTarget, displayValue)}
                      onDoubleClick={
                        col.type === undefined || col.type === "text"
                          ? (event) => {
                              event.preventDefault();
                              cancelPendingSelect();
                              copyCell(displayValue, `${i}:${col.idx}`);
                            }
                          : undefined
                      }
                    >
                      {col.type === "image" && !pivot && raw ? (
                        <TableImage key={String(raw)} value={raw} fallback={displayValue} />
                      ) : col.type === "sparkline" && !pivot ? (
                        <SparklineCell
                          points={sparklineSeries.get(col.name)?.points.get(row) ?? []}
                          yDomain={sparklineSeries.get(col.name)?.domain}
                          beginAtZero={col.y?.beginAtZero}
                          formatX={buildAxisFormatter(col.x, String)}
                          formatY={buildAxisFormatter(
                            col.y,
                            (value) => formatCell(value, col.number, numberFormatters.get(col.name)),
                          )}
                        />
                      ) : (
                        displayValue
                      )}
                      {copiedCellKey === `${i}:${col.idx}` && (
                        <span
                          aria-label="Copied"
                          data-dac-export-control
                          className="pointer-events-none absolute right-2 top-1/2 flex h-4 w-4 -translate-y-1/2 items-center justify-center rounded-full bg-blue-50 text-[11px] font-semibold text-blue-600"
                        >
                          ✓
                        </span>
                      )}
                    </div>
                    {renderCollapsedStack(ci)}
                  </td>
                );
              })}
            </tr>
            );
          })}
        </tbody>
        {grandTotalRow && !grandTotalTop && <tfoot>{grandTotalRow}</tfoot>}
      </table>
      {/* Controls beyond the final column sit in the scroll area's reserved right padding
          and stick to the top with the header while rows scroll. */}
      {trailingGroups.length > 0 && (
        <div role="group" aria-label="Column groups" data-dac-export-control className="sticky -ml-[7px] top-px inline-flex h-[26px] items-start gap-1.5 py-1 align-top" style={{ zIndex: frozenCount + 21, marginRight: -trailingGroupsWidth }}>
          <span aria-hidden="true" className="pointer-events-none absolute bottom-0 left-[7px] top-[18px] border-l border-[var(--dac-border)]" />
          {trailingGroups.map((group) => <div key={group.id} className="shrink-0">{renderGroupToggle(group, true)}</div>)}
        </div>
      )}
      </div>}
      {rowCount > 0 && <div className="mt-auto shrink-0 border-t border-[var(--dac-border)] px-4 pt-1.5 -mb-1 text-[11px] tabular-nums text-[var(--dac-text-muted)]">
        {rowCount.toLocaleString()} {rowCount === 1 ? "row" : "rows"}
      </div>}
    </div>
  );
}

function TableImage({ value, fallback }: { value: unknown; fallback: string }) {
  const [failed, setFailed] = useState(false);
  const src = dashboardImageSrc(value);

  if (!src || failed) return fallback;

  return (
    <img
      src={src}
      alt=""
      loading="lazy"
      referrerPolicy="no-referrer"
      className="h-10 w-auto max-w-[120px] rounded object-cover"
      onError={() => setFailed(true)}
    />
  );
}

function PinIcon() {
  return (
    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden>
      <path d="M12 17v5" />
      <path d="M5 17h14" />
      <path d="M6 3h12l-2 8 3 3H5l3-3-2-8Z" />
    </svg>
  );
}

function SortIndicator({ direction }: { direction: SortDirection | null }) {
  return (
    <span
      data-sort-indicator
      className={`inline-flex flex-col leading-none shrink-0 ${
        direction
          ? "opacity-100"
          : "opacity-40 [@media(hover:hover)]:hidden group-hover/header:inline-flex group-has-[:focus-visible]/header:inline-flex [@media(hover:hover)]:in-data-measuring:!inline-flex"
      }`}
      aria-hidden
    >
      <span className={direction === "asc" ? "text-[var(--dac-accent)]" : "text-[var(--dac-text-muted)] opacity-40"}>
        ▲
      </span>
      <span className={`-mt-1 ${direction === "desc" ? "text-[var(--dac-accent)]" : "text-[var(--dac-text-muted)] opacity-40"}`}>
        ▼
      </span>
    </span>
  );
}

function nextSortState(current: SortState | null, column: string): SortState | null {
  if (!current || current.column !== column) {
    return { column, direction: "asc" };
  }
  if (current.direction === "asc") {
    return { column, direction: "desc" };
  }
  return null;
}

function sortRows(
  rows: unknown[][],
  colIdx: number,
  direction: SortDirection,
  numeric: boolean,
): unknown[][] {
  const indexed = rows.map((row, i) => ({ row, i }));
  indexed.sort((a, b) => {
    const cmp = compareValues(a.row[colIdx], b.row[colIdx], numeric);
    if (cmp !== 0) {
      return direction === "asc" ? cmp : -cmp;
    }
    return a.i - b.i;
  });
  return indexed.map(({ row }) => row);
}

function compareValues(a: unknown, b: unknown, numeric: boolean): number {
  if (a == null && b == null) return 0;
  if (a == null) return 1;
  if (b == null) return -1;

  if (numeric) {
    const na = Number(a);
    const nb = Number(b);
    if (!isNaN(na) && !isNaN(nb)) {
      return na - nb;
    }
  }

  return String(a).localeCompare(String(b), undefined, { numeric: true, sensitivity: "base" });
}

function formatCell(value: unknown, format?: DisplayFormat, formatter?: (val: unknown) => string): string {
  if (value === null || value === undefined) return "—";
  if (formatter && Number.isFinite(Number(value))) return formatter(value);
  if (format === "currency") {
    const num = Number(value);
    return isNaN(num) ? String(value) : `$${num.toLocaleString(undefined, { minimumFractionDigits: 2 })}`;
  }
  if (format === "number") {
    const num = Number(value);
    return isNaN(num) ? String(value) : num.toLocaleString();
  }
  const s = String(value);
  const isoMatch = s.match(/^(\d{4})-(\d{2})-(\d{2})T/);
  if (isoMatch) {
    return `${isoMatch[1]}-${isoMatch[2]}-${isoMatch[3]}`;
  }
  return s;
}
