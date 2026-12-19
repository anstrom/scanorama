import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

// Web UI sessions, for the admin Sessions panel. Admin only: the caller
// renders these only for sessions that may use /auth/sessions.

export type WebSession = components["schemas"]["handlers.WebSession"];

const SESSIONS_KEY = ["auth", "sessions"] as const;

export function useSessions() {
  return useQuery({
    queryKey: SESSIONS_KEY,
    queryFn: async (): Promise<WebSession[]> => {
      const { data, error, response } = await api.GET("/auth/sessions");
      if (error) throw new ApiError(response.status, error);
      return data?.sessions ?? [];
    },
    staleTime: 30_000,
  });
}

/** Ends one session. */
export function useRevokeSession() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.DELETE("/auth/sessions/{id}", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: SESSIONS_KEY }),
  });
}

/** Ends every session of the OIDC user with this subject; returns how many. */
export function useRevokeUserSessions() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (subject: string): Promise<number> => {
      const { data, error, response } = await api.DELETE("/auth/sessions", {
        params: { query: { subject } },
      });
      if (error) throw new ApiError(response.status, error);
      return data?.revoked ?? 0;
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: SESSIONS_KEY }),
  });
}
