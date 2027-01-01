import { useEffect, useRef } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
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

/** Shortest time between two refetches of the hosts list and its stats, however
 * many scans finish, on whichever hosts. */
export const LIST_REFRESH_MS = 10_000;

/** What a scan of the host leaves as it is, by the key after its ID. Discovery,
 * merges and a gateway's ARP table change these, not the scan of a host. */
const UNCHANGED_BY_SCANS = new Set(["networks", "mac-conflicts", "ip-history", "decisions"]);

/** Refetches what a scan may have changed on one host, or with "none" only marks it stale. */
export function refreshHost(queryClient: QueryClient, hostId: string, refetchType: "active" | "none" = "active") {
  void queryClient.invalidateQueries({
    refetchType,
    queryKey: ["hosts", hostId],
    predicate: (q) => !UNCHANGED_BY_SCANS.has(String(q.queryKey[2])),
  });
}

const lists = new WeakMap<QueryClient, { at: number; waiting: boolean }>();

/** Refetches the hosts list and its stats, now or once LIST_REFRESH_MS has passed
 * since the last time. A single host's queries are left to refreshHost. */
export function refreshHostLists(queryClient: QueryClient) {
  const last = lists.get(queryClient) ?? { at: -Infinity, waiting: false };
  lists.set(queryClient, last);
  if (last.waiting) return;
  function refresh() {
    last.at = Date.now();
    last.waiting = false;
    void queryClient.invalidateQueries({
      queryKey: ["hosts"],
      // Hosts that aren't open only become stale, which costs no request.
      predicate: (q) => !isHostQuery(q.queryKey) || !q.isActive(),
    });
  }
  const wait = last.at + LIST_REFRESH_MS - Date.now();
  if (wait <= 0) return refresh();
  last.waiting = true;
  setTimeout(refresh, wait);
}

/** Keys after "hosts" that name a view of many hosts, not the ID of one. */
const LIST_VIEWS = new Set(["coverage", "coverage-details", "changes", "slow-targets"]);

function isHostQuery([, second]: readonly unknown[]) {
  return typeof second === "string" && !LIST_VIEWS.has(second);
}

/** An address in the one form used to compare it, or null for anything else. */
function parseAddress(text: string): string | null {
  if (/^\d+(\.\d+){3}$/.test(text)) return text;
  if (!text.includes(":")) return null;
  // The URL parser writes every spelling of an IPv6 address the same way.
  const url = `http://[${text}]`;
  return URL.canParse(url) ? new URL(url).hostname : null;
}

/**
 * Whether a scan's target, as in the scan_update message, may include one of a
 * host's addresses. A target is a list of addresses, or a network, range or name,
 * which may include any host. So may a message or a host without an address.
 */
function mayTarget(target: string, addresses: string[]) {
  if (addresses.length === 0) return true;
  const own = addresses.map(parseAddress);
  return target.split(",").map((t) => parseAddress(t.trim())).some((t) => t === null || own.includes(t));
}

/**
 * Keeps an open host's details and scan history current while scans run.
 *
 * A scan started from the host panel finishes in the background; nothing
 * else refetches the host, so its ports, OS, device type and scan history
 * would stay stale until the panel is reopened. When a scan of one of its
 * addresses finishes (WebSocket scan_update), this refetches what a scan can
 * change. A scan of any host refreshes the hosts list, which shows them all.
 *
 * As a fallback it polls the scan history while hasPendingScan is true, and
 * refetches the host and the list when that shows the scan has finished. It polls nothing
 * else: refetching all the panel's queries every few seconds used up the API's
 * rate limit.
 */
export function useHostScanRefresh(hostId: string, hasPendingScan: boolean, addresses: string[]) {
  const queryClient = useQueryClient();
  const { manager } = useWs();
  // The host whose pending scan is being followed, if any.
  const pendingHost = useRef<string | null>(null);
  // The refresh scheduled by a WebSocket event, if any.
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  // The same for the hosts list.
  const listTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  // When a WebSocket event last refreshed the host.
  const refreshedAt = useRef(-Infinity);
  const known = useRef(addresses);
  useEffect(() => {
    known.current = addresses;
  });

  useEffect(() => {
    if (!hostId) return;

    const unsubscribe = manager?.on("scan_update", (msg: WsMessage) => {
      const scan = (msg.data ?? {}) as { status?: unknown; target?: unknown };
      if (!FINISHED.has(String(scan.status ?? ""))) return;
      if (mayTarget(String(scan.target ?? ""), known.current)) {
        timer.current ??= setTimeout(() => {
          timer.current = undefined;
          refreshedAt.current = Date.now();
          refreshHost(queryClient, hostId);
        }, HOST_REFRESH_DELAY_MS);
      }
      listTimer.current ??= setTimeout(() => {
        listTimer.current = undefined;
        refreshHostLists(queryClient);
      }, HOST_REFRESH_DELAY_MS);
    });

    return () => {
      unsubscribe?.();
      // The panel may close before a scheduled refresh. The list is still shown
      // then, and the host must not come back from the cache as it was.
      if (timer.current !== undefined) refreshHost(queryClient, hostId, "none");
      if (listTimer.current !== undefined) refreshHostLists(queryClient);
      clearTimeout(timer.current);
      timer.current = undefined;
      clearTimeout(listTimer.current);
      listTimer.current = undefined;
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
        refreshHost(queryClient, hostId);
        refreshHostLists(queryClient);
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
