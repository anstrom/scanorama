import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  getHostsIdDuplicates,
  getHostsIdIpHistory,
  getHostsIdMacConflicts,
  postHostsIdDuplicatesOtherIdDismiss,
  postHostsIdIdentityPreview,
  postHostsIdMacConflictsMacResolve,
  postHostsIdMerge,
  type DbHostDecision,
} from "../generated";
import { ApiError } from "../errors";

export type HostDecision = DbHostDecision;

// Only mounted for an explicit review. Never reuse a previous comparison on reopen.
export function useHostDecisionPreview(hostId: string, body: HostDecision) {
  return useQuery({
    queryKey: ["identity-preview", hostId, body],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await postHostsIdIdentityPreview(hostId, body, { signal });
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
      const { data, error, response } = await getHostsIdIpHistory(hostId);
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
      const { data, error, response } = await getHostsIdMacConflicts(hostId);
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
      const { data, error, response } = await postHostsIdMacConflictsMacResolve(hostId, mac, { action });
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
      const { data, error, response } = await getHostsIdDuplicates(hostId);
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
      const { data, error, response } = await postHostsIdMerge(targetHostId, { source_host_id: sourceHostId });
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
      const { error, response } = await postHostsIdDuplicatesOtherIdDismiss(hostId, otherId);
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: (_data, { hostId, otherId }) => {
      void qc.invalidateQueries({ queryKey: ["hosts", hostId, "duplicates"] });
      void qc.invalidateQueries({ queryKey: ["hosts", otherId, "duplicates"] });
    },
  });
}
