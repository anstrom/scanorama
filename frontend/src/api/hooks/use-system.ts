import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components, operations } from "../types";
import { usePollInterval } from "../poll";

export type VersionInfo = components["schemas"]["api.VersionResponse"];

export function useHealth() {
  return useQuery({
    queryKey: ["health"],
    queryFn: async () => {
      const { data, error } = await api.GET("/health");
      if (error) throw error;
      return data;
    },
    refetchInterval: 30_000,
  });
}

export function useStatus() {
  return useQuery({
    queryKey: ["status"],
    queryFn: async () => {
      const { data, error } = await api.GET("/status");
      if (error) throw error;
      return data;
    },
    refetchInterval: usePollInterval(30_000),
  });
}

export function useVersion() {
  return useQuery({
    queryKey: ["version"],
    queryFn: async () => {
      const { data, error } = await api.GET("/version");
      if (error) throw error;
      return data as VersionInfo | undefined;
    },
    staleTime: Infinity,
  });
}

export function useAdminStatus() {
  return useQuery({
    queryKey: ["admin", "status"],
    queryFn: async () => {
      const { data, error } = await api.GET("/admin/status");
      if (error) throw error;
      return data;
    },
    refetchInterval: usePollInterval(30_000),
  });
}

export function useSNMPCredentialWarnings() {
  return useQuery({
    queryKey: ["admin", "snmp", "credential-warnings"],
    queryFn: async () => {
      const { data, error } = await api.GET("/admin/snmp/credentials");
      if (error) throw error;
      return (data?.credentials ?? []).filter((c) => c.credential_error);
    },
    refetchInterval: usePollInterval(30_000),
  });
}

export function useWorkers() {
  return useQuery({
    queryKey: ["admin", "workers"],
    queryFn: async () => {
      // /admin/workers is not yet reflected in the generated OpenAPI types;
      // cast to any to bypass the path-level type check until types are regenerated.
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      const { data, error } = await (api as any).GET("/admin/workers");
      if (error) throw error;
      return data;
    },
    refetchInterval: usePollInterval(10_000),
  });
}

// ── Logs ───────────────────────────────────────────────────────────────────────

export interface LogEntry {
  time: string;
  level: string;
  message: string;
  component?: string;
  attrs?: Record<string, string>;
}

export interface LogsResponse {
  data: LogEntry[];
  pagination: {
    page: number;
    page_size: number;
    total_items: number;
    total_pages: number;
  };
}

type LogsQuery = NonNullable<operations["getAdminLogs"]["parameters"]["query"]>;

export type LogLevel = NonNullable<LogsQuery["levels"]>[number];

export type LogsFilter = Pick<LogsQuery, "levels" | "search">;

const LOGS_PAGE_SIZE = 50;

/**
 * The newest of the entries' timestamps. The first entry is not always it:
 * entries logged at the same moment can be stored slightly out of time order.
 * Compared by the second and then the fraction, as the server's nanoseconds are
 * finer than a Date and trailing zeros are left out.
 */
export function newestTime(entries: LogEntry[]): string | undefined {
  const key = (time: string): [number, string] => [
    Date.parse(time.replace(/\.\d+/, "")),
    (/\.(\d+)/.exec(time)?.[1] ?? "").padEnd(9, "0"),
  ];
  const isNewer = (a: string, b: string) => {
    const [aSecond, aFraction] = key(a);
    const [bSecond, bFraction] = key(b);
    return aSecond !== bSecond ? aSecond > bSecond : aFraction > bFraction;
  };
  return entries.reduce<string | undefined>(
    (newest, { time }) => (newest === undefined || isNewer(time, newest) ? time : newest),
    undefined,
  );
}

/** Buffered log entries that match the filter, newest first, a page at a time. */
export function useLogs(filter: LogsFilter = {}, { enabled = true } = {}) {
  return useInfiniteQuery({
    queryKey: ["admin", "logs", filter],
    queryFn: async ({ pageParam }) => {
      const { data, error, response } = await api.GET("/admin/logs", {
        params: { query: { ...filter, ...pageParam, page_size: LOGS_PAGE_SIZE } },
      });
      if (error) throw new ApiError(response.status, error);
      return data as LogsResponse;
    },
    initialPageParam: { page: 1 } as { page: number; until?: string },
    getNextPageParam: ({ pagination }, pages) =>
      pagination.page < pagination.total_pages
        ? {
            page: pagination.page + 1,
            // New entries come first and would shift the later pages; leave
            // out those logged since the first page was read.
            until: newestTime(pages[0].data),
          }
        : undefined,
    enabled,
    staleTime: 5_000,
  });
}
