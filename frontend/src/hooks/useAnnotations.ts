import { createContext } from "react";
import { keepPreviousData, useQueries } from "@tanstack/react-query";
import { dataClientKey, useDataClient } from "../api/dataClient";
import { annotationDataId, readAnnotations, type ChartAnnotation } from "../lib/annotations";
import type { Widget, WidgetData } from "../types/dashboard";

/** Whether charts draw their annotation lines; dashboards toggle it. */
export const AnnotationsVisibleContext = createContext(true);

/** The annotations the surrounding chart draws. */
export const ChartAnnotationsContext = createContext<ChartAnnotation[]>([]);

/**
 * Loads the widget's annotation sources. The query key matches useWidgetQuery's,
 * so every chart sharing a source and filters shares one request.
 */
export function useChartAnnotations(
  dashboardName: string,
  widget: Widget,
  filters: Record<string, unknown> | undefined,
  visible: boolean,
): ChartAnnotation[] {
  const client = useDataClient();
  const ids = visible ? (widget.annotations ?? []).map(annotationDataId) : [];
  return useQueries({
    queries: ids.map((id) => ({
      queryKey: ["widget-data", dashboardName, id, filters, dataClientKey(client)],
      queryFn: ({ signal }: { signal: AbortSignal }) => client.fetchWidgetData(dashboardName, id, filters, signal),
      enabled: !!dashboardName,
      placeholderData: keepPreviousData,
    })),
    combine: (results) => results.flatMap((result) => readAnnotations(result.data as WidgetData | undefined)),
  });
}
