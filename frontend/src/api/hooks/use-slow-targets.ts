import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import { retryRateLimitedOnly } from "../query-client";

// Only preview the slowest five. Exclusions are evaluated server-side
// over the entire selection, independent of this display limit.
export function useSlowTargets(targets: string[], activeOnly = false, scanId?: string) {
  const selection = targets.join(",");
  const [settled, setSettled] = useState(selection);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(selection), 250);
    return () => clearTimeout(timer);
  }, [selection]);

  const waiting = !!selection && selection !== settled;
  const query = useQuery({
    queryKey: ["hosts", "slow-targets", selection, activeOnly, scanId],
    enabled: !!scanId || (!!selection && !waiting),
    staleTime: 0,
    retry: retryRateLimitedOnly,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET("/hosts", {
        signal,
        params: {
          query: {
            ...(scanId ? { slow_scan_id: scanId } : { slow_targets: selection }),
            status: activeOnly ? "up" : undefined,
            page_size: 5,
            sort_by: "scan_ms_per_port",
            sort_order: "desc",
          },
        },
      });
      if (error) throw new ApiError(response.status, error);
      const hosts = data?.data ?? [];
      return { hosts, total: data?.pagination?.total_items ?? hosts.length };
    },
  });
  return {
    data: waiting ? undefined : query.data,
    isLoading: waiting || query.isLoading,
    isError: !waiting && query.isError,
  };
}
