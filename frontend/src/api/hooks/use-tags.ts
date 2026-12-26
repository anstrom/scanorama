import { apiFetch } from "../client";
import {
  useQuery,
  useMutation,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import { ApiError } from "../errors";
import type { components } from "../types";

type HostResponse = components["schemas"]["handlers.HostResponse"];

const BASE = import.meta.env.VITE_API_BASE_URL ?? "/api/v1";

export function useTags() {
  return useQuery({
    queryKey: ["tags"],
    queryFn: async () => {
      const res = await apiFetch(`${BASE}/tags`);
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new ApiError(res.status, body);
      }
      const data = (await res.json()) as { tags: string[] };
      return data.tags ?? [];
    },
    staleTime: 30_000,
  });
}

/** The page of hosts that useHosts caches, as far as tags are concerned. */
interface CachedHostList {
  data?: HostResponse[];
}

/**
 * Replaces a host's tags. `savingTags` is the list being saved, for every
 * component that shows the host and also after a remount; undefined when no
 * save is running. A new list has to be based on what the server confirmed, so
 * don't start a save while another one runs.
 */
export function useUpdateHostTags(hostId: string) {
  const queryClient = useQueryClient();
  const mutationKey = ["host-tags", hostId];
  const hostKey = ["hosts", hostId];

  const mutation = useMutation({
    mutationKey,
    mutationFn: async (tags: string[]) => {
      const res = await apiFetch(`${BASE}/hosts/${hostId}/tags`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ tags }),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new ApiError(res.status, body);
      }
      // The server leaves an empty list out of the host.
      return ((await res.json()) as HostResponse).tags ?? [];
    },
    // Runs before the save counts as done, so the cached host has the new tags
    // by the time savingTags is gone.
    onSuccess: async (tags) => {
      // A request sent before the save would bring the old tags back.
      await queryClient.cancelQueries({ queryKey: ["hosts"] });
      queryClient.setQueryData<HostResponse>(hostKey, (host) => host && { ...host, tags });
      queryClient.setQueriesData<CachedHostList>(
        // Host lists are cached under ["hosts", params].
        { predicate: ({ queryKey: [root, params, ...rest] }) =>
            root === "hosts" && typeof params === "object" && rest.length === 0 },
        (list) => list?.data && {
          ...list,
          data: list.data.map((host) => (host.id === hostId ? { ...host, tags } : host)),
        },
      );
      void queryClient.invalidateQueries({ queryKey: ["hosts"] });
      void queryClient.invalidateQueries({ queryKey: ["tags"] });
    },
    // The save may have gone through with only the answer lost.
    onError: () => {
      void queryClient.invalidateQueries({ queryKey: hostKey, exact: true });
    },
  });

  const [savingTags] = useMutationState({
    filters: { mutationKey, exact: true, status: "pending" },
    select: ({ state }) => state.variables as string[],
  });

  return { ...mutation, savingTags };
}
