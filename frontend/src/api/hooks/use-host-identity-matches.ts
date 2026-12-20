import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

export function useHostIdentityMatches(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "identity-matches", query],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/identity-matches",
        { params: { path: { hostId }, query }, signal },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

// useHostIdentityDecisions pages through the recorded merge and keep-separate
// decisions for a host's address pairs, newest first. Deciding a match
// invalidates ["hosts"], which covers this key.
export function useHostIdentityDecisions(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "identity-decisions", query],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/identity-decisions",
        { params: { path: { hostId }, query }, signal },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

export interface HostIdentityDecision {
  hostId: string;
  otherId: string;
  action: "merge" | "keep_separate";
  /** The comparison version the reviewer confirmed, not the latest fetched. */
  evidenceVersion: string;
  /** Names the device a merge creates when neither host has one. */
  deviceName?: string;
}

// useDecideHostIdentityMatch records a reviewer's decision on a pair of hosts
// via POST /hosts/{hostId}/identity-matches/{otherId}/decision. A comparison
// that changed since evidenceVersion answers 409.
export function useDecideHostIdentityMatch() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (decision: HostIdentityDecision) => {
      const { hostId, otherId, action, evidenceVersion, deviceName } = decision;
      const { error, response } = await api.POST(
        "/hosts/{hostId}/identity-matches/{otherId}/decision",
        {
          params: { path: { hostId, otherId } },
          body: {
            action,
            evidence_version: evidenceVersion,
            ...(deviceName ? { device_name: deviceName } : {}),
          },
        },
      );
      if (error) throw new ApiError(response.status, error);
    },
    // Settled, not success: a refused decision (409) means the pair changed.
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["devices"] });
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
    },
  });
}
