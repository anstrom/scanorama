import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { refreshHostProducts } from "./refresh-host-products";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

/** What a user says a host's product is. */
export type HostProductAnswer =
  components["schemas"]["handlers.HostProductRequest"];

export function useProducts(enabled = true) {
  return useQuery({
    queryKey: ["products"],
    enabled,
    gcTime: 0,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/products");
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useHostProducts(id: string) {
  return useQuery({
    queryKey: ["hosts", id, "products"],
    enabled: !!id,
    gcTime: 0,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/hosts/{id}/products", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useSetHostProduct() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      hostId,
      answer,
    }: {
      hostId: string;
      answer: HostProductAnswer;
    }) => {
      const { data, error, response } = await api.PUT("/hosts/{id}/product", {
        params: { path: { id: hostId } },
        body: answer,
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    // Returned so the mutation stays pending until the panel shows the answer.
    onSuccess: (_data, { hostId }) =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["hosts", hostId, "products"] }),
        refreshHostProducts(queryClient, hostId),
      ]),
  });
}

export function useClearHostProduct() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (hostId: string) => {
      const { error, response } = await api.DELETE("/hosts/{id}/product", {
        params: { path: { id: hostId } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: (_data, hostId) =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["hosts", hostId, "products"] }),
        refreshHostProducts(queryClient, hostId),
      ]),
  });
}
