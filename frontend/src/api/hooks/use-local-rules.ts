import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  confirmLocalRules,
  listLocalRules,
  lookupLocalRules,
  previewLocalRules,
  type EvidencerulesLocalRule,
  type HandlersLocalRulePreviewRequest,
  type ServicesLocalRuleList,
  type ServicesLocalRuleLookup,
  type ServicesLocalRuleProposal,
} from "../generated";
import { ApiError } from "../errors";

export type RuleList = ServicesLocalRuleList;
export type LocalRule = EvidencerulesLocalRule;
export type RuleRequest = HandlersLocalRulePreviewRequest;
export type Proposal = ServicesLocalRuleProposal;
export type TimedProposal = Proposal & { deadline?: number };
export type RuleLookup = ServicesLocalRuleLookup;

export function useLocalRules(enabled = true) {
  return useQuery({
    enabled,
    queryKey: ["local-rules"],
    gcTime: 0,
    staleTime: 0,
    queryFn: async ({ client }): Promise<RuleList> => {
      const { data, error, response } = await listLocalRules({ cache: "no-store" });
      if (!data) throw new ApiError(response.status, error);
      // A reload can clear catalog diagnostics even when the revision stays the same.
      void client.invalidateQueries({ queryKey: ["catalog"] });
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
      const { data, error, response } = await lookupLocalRules(id, { cache: "no-store" });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function usePreviewRules() {
  return useMutation({
    gcTime: 0,
    mutationFn: async (body: RuleRequest): Promise<TimedProposal> => {
      const { data, error, response } = await previewLocalRules(body);
      if (!data) throw new ApiError(response.status, error);
      // The same-origin API supplies Date. Use elapsed time from receipt so
      // browser clock skew or changes cannot expire a live server preview.
      const serverTime = Date.parse(response.headers.get("Date") ?? "");
      const remaining = Date.parse(data.expires_at) - serverTime;
      return Number.isFinite(remaining) ? { ...data, deadline: performance.now() + remaining } : data;
    },
  });
}

export function useConfirmRules() {
  const client = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: async (handle: string) => {
      const { data, error, response } = await confirmLocalRules({ handle });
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
