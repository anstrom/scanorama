import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "../errors";
import { getSignInSettings, testSignInConnection, type HandlersSignInSettings } from "../generated";

const SIGN_IN_SETTINGS_KEY = ["admin", "sign-in"] as const;

export function useSignInSettings() {
  return useQuery({
    queryKey: SIGN_IN_SETTINGS_KEY,
    queryFn: async ({ signal }) => {
      const { data, error, response } = await getSignInSettings({ signal });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useTestSignInConnection() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (signal: AbortSignal) => {
      const { data, error, response } = await testSignInConnection({ signal });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: async (connection, signal) => {
      if (signal.aborted) return;
      await queryClient.cancelQueries({ queryKey: SIGN_IN_SETTINGS_KEY });
      queryClient.setQueryData<HandlersSignInSettings>(SIGN_IN_SETTINGS_KEY, (settings) =>
        settings && { ...settings, connection },
      );
    },
  });
}
