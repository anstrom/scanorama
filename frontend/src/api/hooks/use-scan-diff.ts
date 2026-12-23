import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import { retryRateLimitedOnly } from "../query-client";
import type { components } from "../types";

export type ScanDiffEntry = components["schemas"]["db.ScanDiffEntry"];
export type ScanDiff = components["schemas"]["db.ScanDiff"];

/**
 * useScanDiff fetches a diff between two scans of the same host.
 *
 * @param scanAId - Baseline scan ID (older)
 * @param scanBId - Current scan ID (newer)
 * @param hostId - Host to compare when the scans have more than one in common
 *
 * Enabled only when both IDs are provided. Diffs are stable once computed
 * (scan results don't change), so staleTime is set to 60 s.
 */
export function useScanDiff(
  scanAId: string | undefined,
  scanBId: string | undefined,
  hostId?: string,
) {
  return useQuery({
    queryKey: ["scans", "diff", scanAId, scanBId, hostId],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/scans/diff", {
        params: { query: { a: scanAId!, b: scanBId!, host_id: hostId } },
      });
      if (error) throw new ApiError(response.status, error);
      return data as ScanDiff;
    },
    enabled: !!scanAId && !!scanBId,
    retry: retryRateLimitedOnly,
    staleTime: 60_000,
  });
}
