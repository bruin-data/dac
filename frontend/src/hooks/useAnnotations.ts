import { createContext } from "react";
import { useQueries } from "@tanstack/react-query";
import { useDataClient } from "../api/dataClient";
import { annotationDataId, readAnnotations, type ChartAnnotation } from "../lib/annotations";
import type { Widget } from "../types/dashboard";
import { widgetQueryOptions } from "./useWidgetQuery";

export const AnnotationsVisibleContext = createContext(true);

export const ChartAnnotationsContext = createContext<ChartAnnotation[]>([]);

export const AnnotationPresenceContext = createContext<((widgetId: string, draws: boolean) => void) | null>(null);

// Charts sharing a source and filters share one request through the widget query cache.
export function useChartAnnotations(
  dashboardName: string,
  widget: Widget,
  filters: Record<string, unknown> | undefined,
): ChartAnnotation[] {
  const client = useDataClient();
  return useQueries({
    queries: (widget.annotations ?? []).map((name) => widgetQueryOptions(client, dashboardName, annotationDataId(name), filters)),
    combine: (results) => results.flatMap((result) => readAnnotations(result.data)),
  });
}
