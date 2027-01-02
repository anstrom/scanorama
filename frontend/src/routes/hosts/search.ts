// The Hosts page's URL search params: validation, defaults and pruning.

import { z } from "../../lib/zod";
import type { HostSortColumn } from "../../api/hooks/use-hosts";
import { parseFilterParam } from "../../lib/filter-expr";
import { isDeviceType } from "../../lib/device-types";
import { DEFAULT_PAGE_SIZE } from "../../lib/pagination";
import { compact, enumParam, pageSizeParam, positiveIntParam, textParam } from "../../lib/url-state";

export const HOST_STATUSES = ["up", "down", "unknown", "gone"] as const;
export type HostStatus = (typeof HOST_STATUSES)[number];

export function isHostStatus(v: unknown): v is HostStatus {
  return (HOST_STATUSES as readonly unknown[]).includes(v);
}

export const HOST_CLASSIFICATIONS = ["low", "inferred", "confirmed", "manual", "unclassified"] as const;
export const HOST_SORT_COLUMNS = [
  "ip_address",
  "display_name",
  "os_family",
  "status",
  "last_seen",
  "first_seen",
  "vendor",
  "device_type",
  "device_type_confidence",
  "open_ports",
  "scan_count",
  "response_time_ms",
  "response_time_avg_ms",
  "scan_duration_ms",
  "scan_ms_per_port",
  "knowledge_score",
  "last_port_scan",
] as const satisfies readonly HostSortColumn[];

export const DEFAULT_HOST_SORT: HostSortColumn = "last_seen";
export const DEFAULT_HOST_ORDER = "desc";

/**
 * Search params of /hosts. Short keys, and only non-default values appear:
 * q (search text), status, scanning, os, product, type (device type), vendor, class
 * (classification), net (IP address or network in CIDR notation), sort, order,
 * page, size, filter (advanced expression), view ("coverage" shows the coverage
 * panel), hostId (open host), run or scan (shown beside it) and certPort.
 * Invalid values fall back to the default.
 */
export const hostsSearchSchema = z.object({
  hostId: z.string().uuid().optional().catch(undefined),
  // Beside the open host: the report of this Smart Scan run, or this scan.
  run: z.string().uuid().optional().catch(undefined),
  scan: z.string().uuid().optional().catch(undefined),
  certPort: z.number().int().min(1).max(65535).optional().catch(undefined),
  // Links are untrusted: anything that is not a well-formed filter is dropped.
  filter: z.string().refine((f) => parseFilterParam(f) !== null).optional().catch(undefined),
  view: enumParam(["coverage"] as const),
  q: textParam,
  status: enumParam(HOST_STATUSES),
  conflicts: enumParam(["pending", "none"] as const),
  scanning: enumParam(["active", "paused"] as const),
  os: textParam,
  product: z.string().regex(/^(?:[a-z0-9]+(?:-[a-z0-9]+)*|~[0-9a-f]{64})$/).optional().catch(undefined),
  type: z.string().refine(isDeviceType).optional().catch(undefined),
  vendor: textParam,
  class: enumParam(HOST_CLASSIFICATIONS),
  net: z.string().max(64).regex(/^[0-9a-f.:]+(\/\d{1,3})?$/i).optional().catch(undefined),
  // Links from when the Name column showed and sorted by the hostname.
  sort: z.preprocess((v) => (v === "hostname" ? "display_name" : v), enumParam(HOST_SORT_COLUMNS)),
  order: enumParam(["asc", "desc"] as const),
  page: positiveIntParam,
  size: pageSizeParam,
});

export type HostsSearch = z.infer<typeof hostsSearchSchema>;

/** The params that narrow the list; changing one returns to page 1. */
export const HOST_FILTER_KEYS = [
  "q",
  "status",
  "scanning",
  "conflicts",
  "os",
  "product",
  "type",
  "vendor",
  "class",
  "net",
  "filter",
] as const satisfies readonly (keyof HostsSearch)[];

/** Removes defaults (page 1, default sort and size) and empty values. */
export function pruneHostsSearch(s: HostsSearch): HostsSearch {
  const defaultSort =
    (s.sort ?? DEFAULT_HOST_SORT) === DEFAULT_HOST_SORT &&
    (s.order ?? DEFAULT_HOST_ORDER) === DEFAULT_HOST_ORDER;
  return compact({
    ...s,
    sort: defaultSort ? undefined : s.sort,
    order: defaultSort ? undefined : s.order,
    page: s.page === 1 ? undefined : s.page,
    size: s.size === DEFAULT_PAGE_SIZE ? undefined : s.size,
    q: s.q || undefined,
    os: s.os || undefined,
    vendor: s.vendor || undefined,
    filter: s.filter || undefined,
  });
}

/** Applies a change to the search params: filter changes reset the page. */
export function patchHostsSearch(prev: HostsSearch, patch: Partial<HostsSearch>): HostsSearch {
  const next = { ...prev, ...patch };
  const narrows = HOST_FILTER_KEYS.some((k) => k in patch);
  if (narrows || "size" in patch || "sort" in patch || "order" in patch) {
    if (!("page" in patch)) next.page = undefined;
  }
  return pruneHostsSearch(next);
}
