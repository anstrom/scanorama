import { useQuery } from "@tanstack/react-query";
import { getScanDiff, type DbScanDiff, type DbScanDiffEntry } from "../generated";
import { ApiError } from "../errors";
import { retryRateLimitedOnly } from "../query-client";

export type ScanDiffEntry = DbScanDiffEntry;
export type ScanDiff = DbScanDiff;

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
      const { data, error, response } = await getScanDiff({ a: scanAId!, b: scanBId!, host_id: hostId });
      if (error) throw new ApiError(response.status, error);
      return data as ScanDiff;
    },
    enabled: !!scanAId && !!scanBId,
    retry: retryRateLimitedOnly,
    staleTime: 60_000,
  });
}
