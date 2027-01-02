import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "../errors";
import {
  createAPIKey,
  listAPIKeys,
  revokeAPIKey,
  updateAPIKey,
  type HandlersCreateAPIKeyRequest,
  type HandlersUpdateAPIKeyRequest,
} from "../generated";

const API_KEYS_QUERY = ["auth", "api-keys"] as const;

export function useAPIKeys() {
  return useQuery({
    queryKey: API_KEYS_QUERY,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await listAPIKeys({ signal, cache: "no-store" });
      if (!response.ok || !data) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useAPIKeyActions() {
  const queryClient = useQueryClient();
  const refresh = () => void queryClient.invalidateQueries({ queryKey: API_KEYS_QUERY });
  return {
    // Keep the one-time secret out of the query and mutation caches.
    create: async (body: HandlersCreateAPIKeyRequest) => {
      const { data, error, response } = await createAPIKey(body, { cache: "no-store" });
      if (!response.ok || !data?.key) throw new ApiError(response.status, error);
      refresh();
      return data.key;
    },
    update: async (id: string, body: HandlersUpdateAPIKeyRequest) => {
      const { error, response } = await updateAPIKey(id, body, { cache: "no-store" });
      if (!response.ok) throw new ApiError(response.status, error);
      refresh();
    },
    revoke: async (id: string) => {
      const { error, response } = await revokeAPIKey(id);
      if (!response.ok) throw new ApiError(response.status, error);
      refresh();
    },
  };
}
