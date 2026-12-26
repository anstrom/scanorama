import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";
import { charCount } from "../../lib/utils";

export type SearchResultItem = components["schemas"]["db.SearchResult"];
export type SearchResults = components["schemas"]["db.SearchResults"];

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
      const { data, error, response } = await api.GET("/search", {
        params: { query: { q: query, limit: SEARCH_LIMIT } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled,
    staleTime: 0,
  });
}
