import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRefresh, startRefresh, stopRefresh, type ServicesRefreshStatus } from "../generated";
import { ApiError } from "../errors";
import { usePollingPaused } from "../poll";

export type RefreshStatus = ServicesRefreshStatus;

const key = ["refresh"];
const isRunning = (status?: RefreshStatus) =>
  status?.state === "discovering" || status?.state === "scanning";

async function readStatus(signal: AbortSignal) {
  const { data, error, response } = await getRefresh({ signal, cache: "no-store" });
  if (error) throw new ApiError(response.status, error);
  return data;
}

type Command = { action: "start"; networkId?: string } | { action: "stop" };

async function changeRefresh(command: Command) {
  const { data, error, response } = command.action === "stop"
    ? await stopRefresh()
    : await startRefresh(command.networkId ? { network_id: command.networkId } : {});
  if (response.status === 409) return;
  if (error) throw new ApiError(response.status, error);
  return data;
}

export function useRefresh(enabled: boolean) {
  const client = useQueryClient();
  const paused = usePollingPaused();
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => readStatus(signal),
    enabled,
    refetchOnMount: "always",
    refetchOnWindowFocus: "always",
    refetchInterval: paused ? false : (q) => isRunning(q.state.data) ? 2_000 : 60_000,
  });
  const command = useMutation({
    mutationFn: changeRefresh,
    onSuccess: async (status) => {
      // A poll started before the command must not overwrite its response.
      await client.cancelQueries({ queryKey: key });
      if (status) {
        client.setQueryData(key, status);
      } else {
        await client.invalidateQueries({ queryKey: key });
      }
    },
  });
  const running = enabled && isRunning(query.data);
  const failedAction = command.isError ? command.variables.action : undefined;
  return {
    status: enabled ? query.data : undefined,
    running,
    disabled: query.isLoading || running || command.isPending,
    stopping: command.isPending && command.variables.action === "stop",
    failedAction,
    failureStatus: command.error instanceof ApiError ? command.error.status : undefined,
    statusError: query.isError,
    retry: query.refetch,
    start: (networkId?: string) => command.mutate({ action: "start", networkId }),
    stop: () => command.mutate({ action: "stop" }),
  };
}
