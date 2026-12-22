import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

export function useProducts() {
  return useQuery({
    queryKey: ["products"],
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
