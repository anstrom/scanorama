import { useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useWs } from "../lib/use-ws";
import type { WsMessage } from "../lib/ws";

/** Scan statuses after which a host's stored data has changed. */
const FINISHED = new Set(["completed", "failed", "error"]);

/** How long to wait after a scan finishes before refetching, so a burst of
 * finished scans (a smart scan's stages, a bulk scan) costs one refetch. */
export const HOST_REFRESH_DELAY_MS = 1_000;

/** Scan history poll interval while the host has a pending or running scan, in case the
 * WebSocket is down or its event is missed. */
export const PENDING_SCAN_POLL_MS = 5_000;

/**
 * Keeps an open host's details and scan history current while scans run.
 *
 * A scan started from the host panel finishes in the background; nothing
 * else refetches the host, so its ports, OS, device type and scan history
 * would stay stale until the panel is reopened. This refetches every query
 * under ["hosts", hostId] when a scan finishes (WebSocket scan_update). The
 * hosts list query is refreshed too, since its row shows the same fields.
 *
 * As a fallback it polls the scan history while hasPendingScan is true, and
 * refetches the host when that shows the scan has finished. It polls nothing
 * else: the panel has half a dozen queries under ["hosts", hostId], and
 * refetching them all every few seconds used up the API's rate limit.
 */
export function useHostScanRefresh(hostId: string, hasPendingScan: boolean) {
  const queryClient = useQueryClient();
  const { manager } = useWs();
  // The host whose pending scan is being followed, if any.
  const pendingHost = useRef<string | null>(null);
  // The refresh scheduled by a WebSocket event, if any.
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  // When a WebSocket event last refreshed the host.
  const refreshedAt = useRef(-Infinity);

  useEffect(() => {
    if (!hostId) return;

    function refresh() {
      void queryClient.invalidateQueries({ queryKey: ["hosts", hostId] });
      void queryClient.invalidateQueries({
        queryKey: ["hosts"],
        // The list and stats; the host's own queries are refreshed above.
        predicate: (q) => q.queryKey[1] !== hostId,
      });
    }

    const unsubscribe = manager?.on("scan_update", (msg: WsMessage) => {
      const status = String(
        (msg.data as { status?: unknown } | undefined)?.status ?? "",
      );
      if (!FINISHED.has(status)) return;
      timer.current ??= setTimeout(() => {
        timer.current = undefined;
        refreshedAt.current = Date.now();
        refresh();
      }, HOST_REFRESH_DELAY_MS);
    });

    return () => {
      unsubscribe?.();
      clearTimeout(timer.current);
      timer.current = undefined;
    };
  }, [hostId, manager, queryClient]);

  // Separate effect: a pending scan starting or finishing must not cancel a
  // refresh the WebSocket handler has already scheduled.
  useEffect(() => {
    if (!hostId) return;
    if (!hasPendingScan) {
      const finished = pendingHost.current === hostId;
      pendingHost.current = null;
      // A WebSocket refresh fetches the history too, which is often what shows
      // the scan as finished; the host needs no second refresh then.
      const justRefreshed = Date.now() - refreshedAt.current < PENDING_SCAN_POLL_MS;
      if (finished && timer.current === undefined && !justRefreshed) {
        void queryClient.invalidateQueries({ queryKey: ["hosts", hostId] });
      }
      return;
    }
    pendingHost.current = hostId;
    const poll = setInterval(
      () =>
        void queryClient.invalidateQueries({
          queryKey: ["hosts", hostId, "scans"],
        }),
      PENDING_SCAN_POLL_MS,
    );
    return () => clearInterval(poll);
  }, [hostId, hasPendingScan, queryClient]);
}
