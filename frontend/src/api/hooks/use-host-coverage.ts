import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { getHostCoverage, getHostCoverageDetails } from "../generated";
import { ApiError } from "../errors";
import type { HostListFilters } from "./use-hosts";

/**
 * Counts every host matching the list filters, and what is missing for them.
 * Under the "hosts" key, so whatever refreshes the list refreshes the counts.
 */
export function useHostCoverage(filters: HostListFilters, enabled = true) {
  return useQuery({
    enabled,
    queryKey: ["hosts", "coverage", filters],
    queryFn: async () => {
      const { data, error, response } = await getHostCoverage(filters);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    // Keeps the panel, and the focus on its buttons, while a click refilters it.
    placeholderData: keepPreviousData,
  });
}

/** Open ports, identified services and certificates of the hosts in ids (at most 100). */
export function useHostCoverageDetails(ids: string[]) {
  return useQuery({
    enabled: ids.length > 0,
    queryKey: ["hosts", "coverage-details", ids],
    queryFn: async () => {
      const { data, error, response } = await getHostCoverageDetails({ ids: ids.join(",") });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}
