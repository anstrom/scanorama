import { useQuery } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

export type ActivityHistoryEvent = components["schemas"]["handlers.ActivityEvent"];

const ACTIVITY_HISTORY_LIMIT = 50;

/**
 * Fires GET /api/v1/activity once, for the history the Activity panel shows
 * on page load. Events are newest first, in the same shape as /ws messages.
 * It is refetched on every mount, because the live events kept by
 * useActivityFeed start empty again each time the panel mounts; while
 * mounted, new events arrive over the WebSocket instead.
 */
export function useRecentActivity() {
  return useQuery<ActivityHistoryEvent[]>({
    queryKey: ["activity", "recent"],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/activity", {
        params: { query: { limit: ACTIVITY_HISTORY_LIMIT } },
      });
      if (error) throw new ApiError(response.status, error);
      return data?.events ?? [];
    },
    staleTime: Infinity,
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
}
