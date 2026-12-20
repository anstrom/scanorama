import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

export function useHostObservations(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "observations", query],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/observations",
        { params: { path: { hostId }, query } },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
  });
}
