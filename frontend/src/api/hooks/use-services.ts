import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components, operations } from "../types";

// The inventory only changes when a scan finishes, and its queries read the
// whole port history, so a remount or refocus within this window reuses data.
const STALE_TIME_MS = 30_000;

export type ServiceGroup = components["schemas"]["db.ServiceGroup"];
export type ServiceHost = components["schemas"]["db.ServiceHost"];
export type ServiceSummary = components["schemas"]["db.ServiceSummary"];
export type ServiceVersionSpread =
  components["schemas"]["db.ServiceVersionSpread"];

export type ServiceListParams = NonNullable<
  operations["listServices"]["parameters"]["query"]
>;
export type ServiceHostParams =
  operations["listServiceHosts"]["parameters"]["query"];
export type ServiceSummaryParams = NonNullable<
  operations["getServiceSummary"]["parameters"]["query"]
>;

/** An attention signal GET /services can filter by. */
export type ServiceSignal = NonNullable<ServiceListParams["attention"]>;
/** A column GET /services can sort by. */
export type ServiceSortColumn = NonNullable<ServiceListParams["sort_by"]>;

/** One page of service groups: service, product and version with host counts. */
export function useServices(params: ServiceListParams = {}, enabled = true) {
  return useQuery({
    enabled,
    queryKey: ["services", "list", params],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/services", {
        params: { query: params },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    staleTime: STALE_TIME_MS,
    // Keep the rows on screen while a filter or page change loads.
    placeholderData: keepPreviousData,
  });
}

/**
 * The open ports that run one service group. product and version match
 * exactly, and an empty string selects the ports without one, so pass the
 * group's own values. Disabled until a row is expanded.
 */
export function useServiceHosts(params: ServiceHostParams, enabled = true) {
  return useQuery({
    queryKey: ["services", "hosts", params],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/services/hosts", {
        params: { query: params },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    staleTime: STALE_TIME_MS,
    enabled: enabled && !!params.service,
  });
}

/** Inventory totals, group counts per signal and the version spread. */
export function useServiceSummary(
  params: ServiceSummaryParams = {},
  enabled = true,
) {
  return useQuery({
    enabled,
    queryKey: ["services", "summary", params],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/services/summary", {
        params: { query: params },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    staleTime: STALE_TIME_MS,
  });
}

type ReportParams = operations["listServiceReport"]["parameters"];
export type ReportKind = ReportParams["path"]["kind"];
export type ReportQuery = NonNullable<ReportParams["query"]>;
export type ReportGroup = components["schemas"]["db.ReportGroup"];

export function useServiceReport(kind: ReportKind, query: ReportQuery) {
  return useQuery({
    queryKey: ["services", "reports", kind, query],
    staleTime: STALE_TIME_MS,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/services/reports/{kind}", {
        params: { path: { kind }, query },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useReportDevices(kind: ReportKind, key: string, page: number, pageSize: number) {
  return useQuery({
    queryKey: ["services", "reports", kind, key, page, pageSize],
    staleTime: STALE_TIME_MS,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/services/reports/{kind}/{key}/devices", {
        params: { path: { kind, key }, query: { page, page_size: pageSize } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}
