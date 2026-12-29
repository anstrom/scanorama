import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { invalidateClassification } from "./use-hosts";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

export type Decision = components["schemas"]["handlers.HostDecision"];
export type DecisionRequest = components["schemas"]["handlers.HostDecisionRequest"];
const path = "/hosts/{hostId}/identity/decisions";

export function useHostDecisions(hostId: string, page: number) {
  return useQuery({
    queryKey: ["hosts", hostId, "decisions", page],
    gcTime: 0,
    queryFn: async () => {
      const { data, error, response } = await api.GET(path, {
        params: { path: { hostId }, query: { page, page_size: 50 } },
        cache: "no-store",
      });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useDecideIdentity(hostId: string) {
  const client = useQueryClient();
  return useMutation({
    retry: false,
    gcTime: 0,
    mutationFn: async (body: DecisionRequest) => {
      const { error, response } = await api.POST(path, {
        params: { path: { hostId } }, body,
      });
      if (error) throw new ApiError(response.status, error);
    },
    // Include history, coverage and the current detail. A failed response can
    // follow a successful write. Always wait for the refresh before another edit.
    onSettled: () => invalidateClassification(client),
  });
}
