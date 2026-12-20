import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

// useHostAddressCandidates pages through the conflicting MAC reports held for
// a host's address. They stay separate from the host until reviewed; a
// decision on a match invalidates ["hosts"], which covers this key.
export function useHostAddressCandidates(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "address-candidates", query],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/address-candidates",
        { params: { path: { hostId }, query }, signal },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}
