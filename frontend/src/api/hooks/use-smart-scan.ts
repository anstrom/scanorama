import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import { retryRateLimitedOnly } from "../query-client";
import { bulkScope, type BulkHostScope } from "./use-hosts";
import type { components } from "../types";

export type ScanStage = components["schemas"]["services.ScanStage"];
export type SuggestionSummary =
  components["schemas"]["services.SuggestionSummary"];
export type BatchResult = components["schemas"]["services.BatchResult"];

export function useSmartScanStage(hostId: string, enabled = true) {
  return useQuery({
    queryKey: ["smart-scan", "stage", hostId],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/smart-scan/hosts/{id}/stage",
        { params: { path: { id: hostId } } },
      );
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
      const { data, error, response } = await api.GET(
        "/smart-scan/suggestions",
        networkCidr
          ? { params: { query: { network_cidr: networkCidr } } }
          : undefined,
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
      const { data, error, response } = await api.POST(
        "/smart-scan/hosts/{id}/trigger",
        { params: { path: { id: hostId } } },
      );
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

export type ProfileRecommendation =
  components["schemas"]["services.ProfileRecommendation"];

export function useProfileRecommendations(enabled = true) {
  return useQuery({
    queryKey: ["smart-scan", "profile-recommendations"],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/smart-scan/profile-recommendations",
      );
      if (error) throw new ApiError(response.status, error);
      return data ?? [];
    },
    enabled,
    staleTime: 120_000,
    retry: retryRateLimitedOnly,
  });
}

export function useTriggerSmartScanBatch() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (
      body: components["schemas"]["handlers.triggerBatchRequest"],
    ) => {
      const { data, error, response } = await api.POST(
        "/smart-scan/trigger-batch",
        { body },
      );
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
      stage?: components["schemas"]["handlers.triggerFilteredRequest"]["stage"];
    }) => {
      const { body, query } = bulkScope(scope);
      const { data, error, response } = await api.POST("/smart-scan/trigger-filtered", {
        params: { query },
        body: { ...body, stage },
      });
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
