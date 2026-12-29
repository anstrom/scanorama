import { useMutation } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

export type ContributionRequest = components["schemas"]["services.RuleContributionRequest"];
export type ContributionReport = components["schemas"]["services.RuleContributionReport"];

export function useRuleContribution() {
  return useMutation({
    gcTime: 0,
    mutationFn: async (body: ContributionRequest) => {
      const { data, error, response } = await api.POST("/catalog/contributions/preview", { body });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}
