import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  listAuthSessions,
  revokeAuthSession,
  revokeUserAuthSessions,
  type HandlersWebSession,
} from "../generated";
import { ApiError } from "../errors";

// Web UI sessions, for the admin Sessions panel. Admin only: the caller
// renders these only for sessions that may use /auth/sessions.

export type WebSession = HandlersWebSession;

const SESSIONS_KEY = ["auth", "sessions"] as const;

export function useSessions() {
  return useQuery({
    queryKey: SESSIONS_KEY,
    queryFn: async (): Promise<WebSession[]> => {
      const { data, error, response } = await listAuthSessions();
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
      const { error, response } = await revokeAuthSession(id);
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
      const { data, error, response } = await revokeUserAuthSessions({ subject });
      if (error) throw new ApiError(response.status, error);
      return data?.revoked ?? 0;
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: SESSIONS_KEY }),
  });
}
