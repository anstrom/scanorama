import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

type Schemas = components["schemas"];
export type RuleList = Schemas["services.LocalRuleList"];
export type LocalRule = Schemas["evidencerules.LocalRule"];
export type RuleRequest = Schemas["handlers.localRulePreviewRequest"];
export type Proposal = Schemas["services.LocalRuleProposal"];
export type RuleLookup = Schemas["services.LocalRuleLookup"];

export function useLocalRules() {
  return useQuery({
    queryKey: ["local-rules"],
    gcTime: 0,
    staleTime: 0,
    queryFn: async ({ client }): Promise<RuleList> => {
      const { data, error, response } = await api.GET("/local-rules", { cache: "no-store" });
      if (!data) throw new ApiError(response.status, error);
      // Reading the files can publish a new catalog even without a UI save.
      const catalog = client.getQueryState<{ revision: string }>(["catalog"]);
      if (catalog?.data && !catalog.isInvalidated && catalog.data.revision !== data.revision) {
        void client.invalidateQueries({ queryKey: ["catalog"] });
      }
      // A conflict can mean new host evidence even when the files didn't change.
      if (client.getQueryData<RuleList>(["local-rules"])?.revision === data.revision) {
        void client.invalidateQueries({ queryKey: ["local-rule-host"] });
      }
      return data;
    },
  });
}

export function useHostRules(id: string, revision: string) {
  // The list reloads the files. Read the host against that revision afterwards.
  return useQuery({
    queryKey: ["local-rule-host", id, revision],
    gcTime: 0,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/local-rules/hosts/{id}", {
        params: { path: { id } }, cache: "no-store",
      });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function usePreviewRules() {
  return useMutation({
    gcTime: 0,
    mutationFn: async (body: RuleRequest) => {
      const { data, error, response } = await api.POST("/local-rules/preview", { body });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useConfirmRules() {
  const client = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: async (handle: string) => {
      const { data, error, response } = await api.POST("/local-rules/confirm", { body: { handle } });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
    // A change may affect every host. Leave unrelated host data alone.
    onSuccess: () => Promise.all([
      client.invalidateQueries({ queryKey: ["local-rules"], exact: true }),
      client.invalidateQueries({ queryKey: ["catalog"] }),
      client.invalidateQueries({
        queryKey: ["hosts"],
        predicate: ({ queryKey }) => queryKey.length === 2 || queryKey[2] === "identities",
      }),
    ]),
  });
}
