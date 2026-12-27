import type { QueryClient } from "@tanstack/react-query";

/** Refresh host summaries without refetching all the host's subresources. */
export function refreshHostProducts(client: QueryClient, hostId: string) {
  return client.invalidateQueries({
    queryKey: ["hosts"],
    predicate: ({ queryKey }) =>
      queryKey.length === 2 && (queryKey[1] === hostId || typeof queryKey[1] === "object"),
  });
}
