import { useMemo } from "react";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

export interface ScanResultEntry {
  id?: string;
  host_ip?: string;
  hostname?: string;
  port?: number;
  protocol?: string;
  state?: string;
  service?: string;
  version?: string;
  banner?: string;
  scan_time?: string;
  os_name?: string;
  os_family?: string;
  os_version?: string;
  os_confidence?: number;
}

export interface ScanResultsSummary {
  scan_id?: string;
  total_hosts?: number;
  total_ports?: number;
  open_ports?: number;
  closed_ports?: number;
  duration?: string;
}

export interface ScanResultsData {
  scan_id?: string;
  total_hosts?: number;
  total_ports?: number;
  open_ports?: number;
  closed_ports?: number;
  generated_at?: string;
  results?: ScanResultEntry[];
  summary?: ScanResultsSummary;
  pagination?: {
    page?: number;
    page_size?: number;
    total_items?: number;
    total_pages?: number;
  };
}

type ScanStatus =
  | "pending"
  | "running"
  | "completed"
  | "failed"
  | "cancelled"
  | "stopped";

interface ScanListParams {
  page?: number;
  page_size?: number;
  status?: ScanStatus;
  sort_by?: string;
  sort_order?: "asc" | "desc";
}

export function useScans(params: ScanListParams = {}) {
  return useQuery({
    queryKey: ["scans", "list", params],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans", {
        // Cast to any: the generated types are narrower than what the API
        // actually accepts (sort_by, sort_order, stopped status are not in the spec yet).
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        params: { query: params as any },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    refetchInterval: (query) => {
      const scans = query.state.data?.data ?? [];
      const hasActive = scans.some(
        (s) => s.status === "pending" || s.status === "running",
      );
      return hasActive ? 3_000 : false;
    },
  });
}

export function useScan(id: string) {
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
  });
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
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["scans"] });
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
      profile_id?: string;
      scan_type?: ScanType;
      ports?: string;
      os_detection?: boolean;
      description?: string;
    }) => {
      const { data, error, response } = await api.POST("/scans", { body });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["scans"] });
    },
  });
}

export function useScanResults(scanId: string, scanStatus?: string) {
  return useQuery({
    queryKey: ["scans", "results", scanId],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/scans/{scanId}/results",
        {
          params: { path: { scanId } },
        },
      );
      if (error) throw new ApiError(response.status, error);
      return data as ScanResultsData | undefined;
    },
    enabled: !!scanId,
    refetchInterval:
      scanStatus === "pending" || scanStatus === "running" ? 3_000 : false,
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
    refetchInterval: 30_000,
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
} {
  const { data, isLoading } = useQuery({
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

  return { data: activity, isLoading };
}
