import { useQuery } from "@tanstack/react-query";
import { authGeneration } from "../../lib/auth";
import {
  catalogProductCounts,
  getCatalogProduct,
  listCatalogProducts,
  type ServicesCatalogList,
  type ServicesCatalogProduct,
} from "../generated";
import { ApiError } from "../errors";

export type CatalogProduct = ServicesCatalogProduct;
type CatalogList = ServicesCatalogList & { etag: string | null };

export function useCatalog() {
  return useQuery({
    queryKey: ["catalog"],
    gcTime: 0,
    queryFn: async ({ client, queryKey }): Promise<CatalogList> => {
      // Keep the validator with its response, in this session's memory only.
      const generation = authGeneration();
      const previous = client.getQueryData<CatalogList>(queryKey);
      const { data, error, response } = await listCatalogProducts({ cache: "no-store", headers: previous?.etag ? { "If-None-Match": previous.etag } : {} });
      if (generation !== authGeneration()) throw new ApiError(401, { message: "Session changed." });
      if (response.status === 304 && previous) return previous;
      if (!data) throw new ApiError(response.status, error);
      return { ...data, etag: response.headers.get("ETag") };
    },
  });
}

export function useCatalogProduct(id: string) {
  return useQuery({
    queryKey: ["catalog", id],
    gcTime: 0,
    retry: false,
    queryFn: async () => {
      const { data, error, response } = await getCatalogProduct(id, { cache: "no-store" });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}

// Inventory changes independently of the catalog ETag. Keep counts in the
// same invalidation group so a local rule edit refreshes both.
export function useProductCounts() {
  return useQuery({
    queryKey: ["catalog", "inventory", "counts"],
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const generation = authGeneration();
      const { data, error, response } = await catalogProductCounts({ cache: "no-store", signal });
      if (generation !== authGeneration()) throw new ApiError(401, { message: "Session changed." });
      if (!data) throw new ApiError(response.status, error);
      return data;
    },
  });
}
