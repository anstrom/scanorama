import { useMutation } from "@tanstack/react-query";
import {
  previewRuleContribution,
  type ServicesRuleContributionReport,
  type ServicesRuleContributionRequest,
} from "../generated";
import { ApiError } from "../errors";

export type ContributionRequest = ServicesRuleContributionRequest;
export type ContributionReport = ServicesRuleContributionReport;

export function useRuleContribution() {
  return useMutation({
    gcTime: 0,
    mutationFn: async (body: ContributionRequest) => {
      const { data, error, response } = await previewRuleContribution(body);
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}
