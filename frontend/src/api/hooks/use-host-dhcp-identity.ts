import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

export type HostDecision = components["schemas"]["db.HostDecision"];

// Only mounted for an explicit review. Never reuse a previous comparison on reopen.
export function useHostDecisionPreview(hostId: string, body: HostDecision) {
  return useQuery({
    queryKey: ["identity-preview", hostId, body],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.POST("/hosts/{id}/identity-preview", {
        params: { path: { id: hostId } }, body, signal,
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  });
}

export function useHostIPHistory(hostId: string) {
  return useQuery({
    queryKey: ["hosts", hostId, "ip-history"],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/hosts/{id}/ip-history",
        { params: { path: { id: hostId } } },
      );
      if (error) throw new ApiError(response.status, error);
      return data ?? [];
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

export function useHostMACConflicts(hostId: string) {
  return useQuery({
    queryKey: ["hosts", hostId, "mac-conflicts"],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/hosts/{id}/mac-conflicts",
        { params: { path: { id: hostId } } },
      );
      if (error) throw new ApiError(response.status, error);
      return data ?? [];
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

export function useResolveHostMACConflict() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      hostId,
      mac,
      action,
    }: {
      hostId: string;
      mac: string;
      action: "same_host" | "new_host";
    }) => {
      const { data, error, response } = await api.POST(
        "/hosts/{id}/mac-conflicts/{mac}/resolve",
        {
          params: { path: { id: hostId, mac } },
          body: { action },
        },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: (_data, { action }) => {
      void qc.invalidateQueries({ queryKey: ["hosts"] });
      void qc.invalidateQueries({ queryKey: ["stats"] });
      if (action === "new_host") {
        void qc.invalidateQueries({ queryKey: ["networks"] });
      }
    },
  });
}

export function useHostDuplicates(hostId: string) {
  return useQuery({
    queryKey: ["hosts", hostId, "duplicates"],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/hosts/{id}/duplicates",
        { params: { path: { id: hostId } } },
      );
      if (error) throw new ApiError(response.status, error);
      return data ?? [];
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

export function useMergeHosts() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      targetHostId,
      sourceHostId,
    }: {
      targetHostId: string;
      sourceHostId: string;
    }) => {
      const { data, error, response } = await api.POST("/hosts/{id}/merge", {
        params: { path: { id: targetHostId } },
        body: { source_host_id: sourceHostId },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: (_data, { sourceHostId }) => {
      qc.removeQueries({ queryKey: ["hosts", sourceHostId] });
      void qc.invalidateQueries({ queryKey: ["stats"] });
      void qc.invalidateQueries({ queryKey: ["hosts"] });
      void qc.invalidateQueries({ queryKey: ["networks"] });
    },
  });
}

export function useDismissHostDuplicate() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({
      hostId,
      otherId,
    }: {
      hostId: string;
      otherId: string;
    }) => {
      const { error, response } = await api.POST(
        "/hosts/{id}/duplicates/{otherId}/dismiss",
        { params: { path: { id: hostId, otherId } } },
      );
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: (_data, { hostId, otherId }) => {
      void qc.invalidateQueries({ queryKey: ["hosts", hostId, "duplicates"] });
      void qc.invalidateQueries({ queryKey: ["hosts", otherId, "duplicates"] });
    },
  });
}
