import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  getSmartScanSuggestions,
  triggerSmartScanBatch,
  triggerSmartScanFiltered,
  type HandlersTriggerBatchRequest,
  type HandlersTriggerFilteredRequest,
  type ServicesBatchResult,
  type ServicesSuggestionSummary,
} from "../generated";
import { ApiError } from "../errors";
import { bulkScope, type BulkHostScope } from "./use-hosts";

export type SuggestionSummary = ServicesSuggestionSummary;
export type BatchResult = ServicesBatchResult;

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
