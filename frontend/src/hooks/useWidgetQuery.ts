import { useQuery, keepPreviousData, queryOptions } from "@tanstack/react-query";
import { dataClientKey, useDataClient, type DataClient } from "../api/dataClient";
import type { WidgetData } from "../types/dashboard";

export function widgetQueryOptions(
  client: DataClient,
  dashboardName: string,
  widgetId: string,
  filters?: Record<string, unknown>,
  enabled = true,
) {
  return queryOptions<WidgetData>({
    queryKey: ["widget-data", dashboardName, widgetId, filters, dataClientKey(client)],
    queryFn: ({ signal }) => client.fetchWidgetData(dashboardName, widgetId, filters, signal),
    enabled: enabled && !!dashboardName && !!widgetId,
    placeholderData: keepPreviousData,
  });
}

/**
 * Fetches data for a single widget via its own API call.
 * Uses React Query for caching, deduplication, and automatic refetch
 * when filters change.
 */
export function useWidgetQuery(
  dashboardName: string,
  widgetId: string,
  filters?: Record<string, unknown>,
  enabled = true,
) {
  return useQuery(widgetQueryOptions(useDataClient(), dashboardName, widgetId, filters, enabled));
}
