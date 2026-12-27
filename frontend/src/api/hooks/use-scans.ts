import { useMemo } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { usePollInterval, usePollingPaused } from "../poll";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components, operations } from "../types";

type ScanResultsResponse =
  components["schemas"]["handlers.ScanResultsResponse"];

/** Results per page of GET /scans/{scanId}/results; the API's maximum. */
export const SCAN_RESULTS_PAGE_SIZE = 100;

type ScanListParams = NonNullable<
  operations["listScans"]["parameters"]["query"]
>;

/** A column GET /scans can sort by. */
export type ScanSortColumn = NonNullable<ScanListParams["sort_by"]>;

export function useScans(params: ScanListParams = {}, enabled = true) {
  const paused = usePollingPaused();
  return useQuery({
    queryKey: ["scans", "list", params],
    enabled,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans", {
        params: { query: params },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    refetchInterval: paused
      ? false
      : (query) => {
          const scans = query.state.data?.data ?? [];
          const hasActive = scans.some(
            (s) => s.status === "pending" || s.status === "running",
          );
          return hasActive ? 3_000 : false;
        },
  });
}

export function useScan(id: string) {
  const paused = usePollingPaused();
  return useQuery({
    queryKey: ["scans", "detail", id],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans/{scanId}", {
        params: { path: { scanId: id } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
    // Follow a pending or running scan until it finishes, so a detail panel
    // opened for a scan that was just started shows its progress and result.
    refetchInterval: paused
      ? false
      : (query) =>
          isActiveScanStatus(query.state.data?.status)
            ? ACTIVE_SCAN_POLL_MS
            : false,
  });
}

/** Poll interval for a pending or running scan's detail and results. */
export const ACTIVE_SCAN_POLL_MS = 3_000;

function isActiveScanStatus(status: string | undefined): boolean {
  return status === "pending" || status === "running";
}

export function useStartScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scanId: string) => {
      const { data, error, response } = await api.POST(
        "/scans/{scanId}/start",
        {
          params: { path: { scanId } },
        },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      // Host scan history and the open host panel list scans too.
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["scans"] });
    },
  });
}

export function useStopScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scanId: string) => {
      const { data, error, response } = await api.POST("/scans/{scanId}/stop", {
        params: { path: { scanId } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["scans"] });
    },
  });
}

export function useDeleteScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scanId: string) => {
      const { error, response } = await api.DELETE("/scans/{scanId}", {
        params: { path: { scanId } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: (_data, scanId) => {
      // Back can return to the deleted scan's link; it must not open from cache.
      queryClient.removeQueries({ queryKey: ["scans", "detail", scanId] });
      queryClient.invalidateQueries({ queryKey: ["scans"] });
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["services"] });
      queryClient.invalidateQueries({ queryKey: ["stats"] });
    },
  });
}

export type ScanType =
  | "connect"
  | "syn"
  | "ack"
  | "udp"
  | "aggressive"
  | "comprehensive";

export function useCreateScan() {
  const queryClient = useQueryClient();
  return useMutation({
    /**
     * Without profile_id, scan_type and ports are required. With it, they and
     * os_detection are optional overrides of the profile's values.
     */
    mutationFn: async (body: {
      name: string;
      targets: string[];
      target_host_ids?: Record<string, string>;
      profile_id?: string;
      scan_type?: ScanType;
      ports?: string;
      os_detection?: boolean;
      exclude_slow?: boolean;
      description?: string;
    }) => {
      const { data, error, response } = await api.POST("/scans", { body });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      // Host scan history and the open host panel list scans too.
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["scans"] });
    },
  });
}

/**
 * One page of a scan's results. Results read while the scan was active are
 * cached apart from its final ones: the scan's status and its results are polled
 * separately, so the last results read before it finished can lack ports.
 */
export function useScanResults(
  scanId: string,
  scanStatus?: string,
  page = 1,
  { state, pageSize = SCAN_RESULTS_PAGE_SIZE }: {
    state?: "open" | "closed" | "filtered" | "unknown";
    pageSize?: number;
  } = {},
) {
  const active = isActiveScanStatus(scanStatus);
  const pageKey = ["scans", "results", scanId, page, pageSize, state];
  return useQuery({
    queryKey: [...pageKey, active ? "active" : "final"],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/scans/{scanId}/results",
        {
          params: {
            path: { scanId },
            query: { page, page_size: pageSize, ...(state && { state }) },
          },
        },
      );
      if (error) throw new ApiError(response.status, error);
      return data as ScanResultsResponse | undefined;
    },
    enabled: !!scanId,
    // Keep showing this page while its final results load.
    placeholderData: (previous, previousQuery) =>
      pageKey.every((part, i) => part === previousQuery?.queryKey[i])
        ? previous
        : undefined,
    refetchInterval: usePollInterval(active ? ACTIVE_SCAN_POLL_MS : false),
  });
}

export function useRecentScans(limit = 5) {
  return useQuery({
    queryKey: ["scans", "recent", limit],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans", {
        params: { query: { page: 1, page_size: limit } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    refetchInterval: usePollInterval(30_000),
  });
}

/**
 * Scans that are running now. Shares the "recent" prefix so that whatever
 * refetches the recent scans refetches these too.
 */
export function useRunningScans() {
  return useQuery({
    queryKey: ["scans", "recent", "running"],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans", {
        params: { query: { status: "running", page: 1, page_size: 100 } },
      });
      if (error) throw new ApiError(response.status, error);
      return data.data ?? [];
    },
    refetchInterval: usePollInterval(30_000),
  });
}

export interface ScanActivityDay {
  date: string;
  completed: number;
  failed: number;
  running: number;
}

export function useScanActivity(): {
  data: ScanActivityDay[];
  isLoading: boolean;
  isError: boolean;
  refetch: () => void;
} {
  const { data, isLoading, isError, refetch } = useQuery({
    queryKey: ["scans", "activity"],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans/activity", {
        params: { query: { days: 7 } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    staleTime: 5 * 60 * 1000,
  });

  // The server returns one entry per UTC day, oldest first, ending today.
  // Days are labelled in UTC to match the server's buckets.
  const activity: ScanActivityDay[] = useMemo(() => {
    const todayUTC = new Date().toISOString().slice(0, 10);
    return (data ?? []).map((d) => ({
      date:
        d.date === todayUTC
          ? "Today"
          : new Date(`${d.date}T00:00:00Z`).toLocaleDateString("en-US", {
              weekday: "short",
              timeZone: "UTC",
            }),
      completed: d.completed ?? 0,
      failed: d.failed ?? 0,
      running: d.running ?? 0,
    }));
  }, [data]);

  // A failed refetch leaves the days that loaded before.
  return { data: activity, isLoading, isError: isError && !data, refetch: () => void refetch() };
}
