import { useQuery } from "@tanstack/react-query";
import { globalSearch, type DbSearchResult, type DbSearchResults } from "../generated";
import { ApiError } from "../errors";
import { charCount } from "../../lib/utils";

export type SearchResultItem = DbSearchResult;
export type SearchResults = DbSearchResults;

const SEARCH_LIMIT = 10;

/**
 * Fires GET /api/v1/search?q=<query>&limit=10.
 * Enabled only when query has at least 2 characters.
 * staleTime: 0 — search results should always be fresh.
 */
export function useSearch(query: string) {
  const enabled = charCount(query) >= 2;

  return useQuery<SearchResults>({
    queryKey: ["search", query],
    queryFn: async () => {
      const { data, error, response } = await globalSearch({ q: query, limit: SEARCH_LIMIT });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled,
    staleTime: 0,
  });
}
