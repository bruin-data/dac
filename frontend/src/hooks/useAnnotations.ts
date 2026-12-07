import { createContext } from "react";
import { useQueries } from "@tanstack/react-query";
import { useDataClient } from "../api/dataClient";
import { annotationDataId, readAnnotations, type ChartAnnotation } from "../lib/annotations";
import type { Widget } from "../types/dashboard";
import { widgetQueryOptions } from "./useWidgetQuery";

export const AnnotationsVisibleContext = createContext(true);

export interface ChartAnnotations {
  items: ChartAnnotation[];
  failed: { name: string; error: string }[];
}

export const ChartAnnotationsContext = createContext<ChartAnnotations>({ items: [], failed: [] });

export const AnnotationPresenceContext = createContext<((widgetId: string, draws: boolean) => void) | null>(null);

// Charts sharing a source and filters share one request through the widget query cache.
export function useChartAnnotations(
  dashboardName: string,
  widget: Widget,
  filters: Record<string, unknown> | undefined,
): ChartAnnotations {
  const client = useDataClient();
  const names = widget.annotations ?? [];
  return useQueries({
    queries: names.map((name) => widgetQueryOptions(client, dashboardName, annotationDataId(name), filters)),
    combine: (results) => ({
      items: results.flatMap((result) => readAnnotations(result.data)),
      failed: results.flatMap((result, i) => {
        const error = result.error?.message ?? result.data?.error;
        return error ? [{ name: names[i], error }] : [];
      }),
    }),
  });
}
