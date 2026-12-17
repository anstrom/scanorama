import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useWs } from "../lib/use-ws";
import type { WsMessage } from "../lib/ws";

/** Scan statuses after which a host's stored data has changed. */
const FINISHED = new Set(["completed", "failed", "error"]);

/** How long to wait after a scan finishes before refetching, so a burst of
 * finished scans (a smart scan's stages, a bulk scan) costs one refetch. */
export const HOST_REFRESH_DELAY_MS = 1_000;

/** Poll interval while the host has a pending or running scan, in case the
 * WebSocket is down or its event is missed. */
export const PENDING_SCAN_POLL_MS = 5_000;

/**
 * Keeps an open host's details and scan history current while scans run.
 *
 * A scan started from the host panel finishes in the background; nothing
 * else refetches the host, so its ports, OS, device type and scan history
 * would stay stale until the panel is reopened. This refetches every query
 * under ["hosts", hostId] when a scan finishes (WebSocket scan_update), and
 * polls while hasPendingScan is true as a fallback. The hosts list query is
 * refreshed too, since its row shows the same fields.
 */
export function useHostScanRefresh(hostId: string, hasPendingScan: boolean) {
  const queryClient = useQueryClient();
  const { manager } = useWs();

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

    let timer: ReturnType<typeof setTimeout> | undefined;
    const unsubscribe = manager?.on("scan_update", (msg: WsMessage) => {
      const status = String(
        (msg.data as { status?: unknown } | undefined)?.status ?? "",
      );
      if (!FINISHED.has(status)) return;
      timer ??= setTimeout(() => {
        timer = undefined;
        refresh();
      }, HOST_REFRESH_DELAY_MS);
    });

    return () => {
      unsubscribe?.();
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [hostId, manager, queryClient]);

  // Separate effect: a pending scan starting or finishing must not cancel a
  // refresh the WebSocket handler has already scheduled.
  useEffect(() => {
    if (!hostId || !hasPendingScan) return;
    const poll = setInterval(
      () => void queryClient.invalidateQueries({ queryKey: ["hosts", hostId] }),
      PENDING_SCAN_POLL_MS,
    );
    return () => clearInterval(poll);
  }, [hostId, hasPendingScan, queryClient]);
}
