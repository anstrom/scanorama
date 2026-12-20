import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

export function useHostIdentityMatches(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "identity-matches", query],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/identity-matches",
        { params: { path: { hostId }, query }, signal },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}
