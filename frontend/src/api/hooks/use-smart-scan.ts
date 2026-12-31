import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  evaluateHostStage,
  getSmartScanSuggestions,
  triggerSmartScan,
  triggerSmartScanBatch,
  triggerSmartScanFiltered,
  type HandlersTriggerBatchRequest,
  type HandlersTriggerFilteredRequest,
  type ServicesBatchResult,
  type ServicesScanStage,
  type ServicesSuggestionSummary,
} from "../generated";
import { ApiError } from "../errors";
import { bulkScope, type BulkHostScope } from "./use-hosts";

export type ScanStage = ServicesScanStage;
export type SuggestionSummary = ServicesSuggestionSummary;
export type BatchResult = ServicesBatchResult;

export function useSmartScanStage(hostId: string, enabled = true) {
  return useQuery({
    queryKey: ["smart-scan", "stage", hostId],
    queryFn: async () => {
      const { data, error, response } = await evaluateHostStage(hostId);
      if (error) throw new ApiError(response.status, error);
      return data as ScanStage;
    },
    enabled: enabled && !!hostId,
    staleTime: 30_000,
  });
}

/**
 * Knowledge-gap counts for Smart scan, fleet-wide or, with networkCidr, for
 * hosts inside that CIDR (a bare IP matches one host).
 */
export function useSmartScanSuggestions(enabled = true, networkCidr?: string) {
  return useQuery({
    queryKey: ["smart-scan", "suggestions", networkCidr ?? ""],
    queryFn: async () => {
      const { data, error, response } = await getSmartScanSuggestions(
        networkCidr ? { network_cidr: networkCidr } : undefined,
      );
      if (error) throw new ApiError(response.status, error);
      return data as SuggestionSummary;
    },
    enabled,
    staleTime: 60_000,
  });
}

export type TriggerHostResponse = {
  host_id?: string;
  queued?: boolean;
  scan_id?: string;
  message?: string;
};

export function useTriggerSmartScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (hostId: string) => {
      const { data, error, response } = await triggerSmartScan(hostId);
      if (error) throw new ApiError(response.status, error);
      return data as TriggerHostResponse;
    },
    onSuccess: () => {
      // Host scan history and the open host panel list scans too.
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["scans"] });
      queryClient.invalidateQueries({ queryKey: ["smart-scan"] });
    },
  });
}

export function useTriggerSmartScanBatch() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (
      body: HandlersTriggerBatchRequest,
    ) => {
      const { data, error, response } = await triggerSmartScanBatch(body);
      if (error) throw new ApiError(response.status, error);
      return data as BatchResult;
    },
    onSuccess: () => {
      // Host scan history and the open host panel list scans too.
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["scans"] });
      queryClient.invalidateQueries({ queryKey: ["smart-scan"] });
    },
  });
}

/** Queues a smart scan of the listed hosts, or of every host the list filters match. */
export function useTriggerSmartScanFiltered() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      scope,
      stage,
    }: {
      scope: BulkHostScope;
      stage?: HandlersTriggerFilteredRequest["stage"];
    }) => {
      const { body, query } = bulkScope(scope);
      const { data, error, response } = await triggerSmartScanFiltered({ ...body, stage }, query);
      if (error) throw new ApiError(response.status, error);
      return data as BatchResult;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["scans"] });
      queryClient.invalidateQueries({ queryKey: ["smart-scan"] });
    },
  });
}
