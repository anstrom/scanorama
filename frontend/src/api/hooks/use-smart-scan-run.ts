import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import {
  getSmartScanRun,
  startSmartScanRun,
  stopSmartScanRun,
  type HandlersSmartRunConflict,
  type ServicesSmartRunResponse,
} from "../generated";
import { ApiError, isConflict } from "../errors";
import { usePollingPaused } from "../poll";
import { refreshHost, refreshHostLists } from "../../hooks/use-host-scan-refresh";
import { ACTIVE_SCAN_POLL_MS } from "./use-scans";

export type SmartScanRun = ServicesSmartRunResponse;

const runKey = (hostId: string) => ["smart-scan", "run", hostId];

const isRunning = (run: SmartScanRun | null | undefined) => run?.state === "running";

/** The host's current or latest run; null when it never had one. */
async function fetchRun(hostId: string): Promise<SmartScanRun | null> {
  const { data, error, response } = await getSmartScanRun(hostId);
  if (error && response.status === 404) return null;
  if (error) throw new ApiError(response.status, error);
  return data ?? null;
}

// A poll already under way would overwrite the newer report with an older one.
async function storeRun(queryClient: QueryClient, hostId: string, run: SmartScanRun) {
  await queryClient.cancelQueries({ queryKey: runKey(hostId) });
  queryClient.setQueryData(runKey(hostId), run);
}

/**
 * Follows the host's current or latest full Smart Scan, polling while it runs.
 * Fetches it on every mount: another session may have started one since.
 */
export function useSmartScanRun(hostId: string) {
  const paused = usePollingPaused();
  return useQuery({
    queryKey: runKey(hostId),
    queryFn: () => fetchRun(hostId),
    enabled: !!hostId,
    refetchOnMount: "always",
    refetchInterval: paused
      ? false
      : (query) => (isRunning(query.state.data) ? ACTIVE_SCAN_POLL_MS : false),
  });
}

/**
 * Starts a full Smart Scan of one host. If one is already active, resolves to
 * the host's latest run, which may have ended by then, or to null if that
 * can't be read now.
 */
export function useStartSmartScanRun() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (hostId: string) => {
      const { data, error, response } = await startSmartScanRun(hostId);
      if (!error) return data as SmartScanRun;
      const refusal = new ApiError(response.status, error);
      if (!isConflict(refusal) || (error as HandlersSmartRunConflict).reason !== "run_active") throw refusal;
      return fetchRun(hostId).catch(() => null);
    },
    onSuccess: (run, hostId) => run
      ? storeRun(queryClient, hostId, run)
      : queryClient.invalidateQueries({ queryKey: runKey(hostId) }),
  });
}

/**
 * Stops one run. The API refuses when a newer run of the host has taken its
 * place; the newer one is then fetched.
 */
export function useStopSmartScanRun() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ hostId, runId }: { hostId: string; runId: string }) => {
      const { data, error, response } = await stopSmartScanRun(hostId, { run_id: runId });
      if (error) throw new ApiError(response.status, error);
      return data as SmartScanRun;
    },
    onSuccess: (run, { hostId }) => storeRun(queryClient, hostId, run),
    onError: (refusal, { hostId }) => isConflict(refusal)
      ? queryClient.invalidateQueries({ queryKey: runKey(hostId) })
      : undefined,
  });
}

/** Refetches the host, the hosts list and scans once a run that was seen running has ended. */
export function useSmartScanRunRefresh(run: SmartScanRun | null | undefined) {
  const queryClient = useQueryClient();
  const followed = useRef<string | undefined>(undefined);
  const id = run?.id;
  const hostId = run?.host_id;
  const running = isRunning(run);

  useEffect(() => {
    if (running) {
      followed.current = id;
    } else if (id && followed.current === id) {
      followed.current = undefined;
      if (hostId) refreshHost(queryClient, hostId);
      refreshHostLists(queryClient);
      void queryClient.invalidateQueries({ queryKey: ["scans"] });
    }
  }, [id, hostId, running, queryClient]);
}
