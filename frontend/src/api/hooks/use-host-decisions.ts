import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { invalidateClassification } from "./use-hosts";
import {
  decideHostIdentity,
  listHostDecisions,
  type HandlersHostDecision,
  type HandlersHostDecisionRequest,
} from "../generated";
import { ApiError } from "../errors";

export type Decision = HandlersHostDecision;
export type DecisionRequest = HandlersHostDecisionRequest;

export function useHostDecisions(hostId: string, page: number) {
  return useQuery({
    queryKey: ["hosts", hostId, "decisions", page],
    gcTime: 0,
    queryFn: async () => {
      const { data, error, response } = await listHostDecisions(
        hostId, { page, page_size: 50 }, { cache: "no-store" },
      );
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
      const { error, response } = await decideHostIdentity(hostId, body);
      if (error) throw new ApiError(response.status, error);
    },
    // Include history, coverage and the current detail. A failed response can
    // follow a successful write. Always wait for the refresh before another edit.
    onSettled: () => invalidateClassification(client),
  });
}
