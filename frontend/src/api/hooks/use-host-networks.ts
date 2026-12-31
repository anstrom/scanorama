import { useQuery } from "@tanstack/react-query";
import { getHostNetworks } from "../generated";
import { ApiError } from "../errors";

export function useHostNetworks(id: string) {
  return useQuery({
    queryKey: ["hosts", id, "networks"],
    queryFn: async () => {
      const { data, error, response } = await getHostNetworks(id);
      if (error) throw new ApiError(response.status, error);
      return data ?? [];
    },
    enabled: !!id,
    staleTime: 30_000,
  });
}
