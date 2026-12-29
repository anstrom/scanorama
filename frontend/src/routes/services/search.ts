// The Services page's URL search params: validation, defaults and pruning.

import { z } from "../../lib/zod";
import type { ServiceSignal, ServiceSortColumn } from "../../api/hooks/use-services";
import { compact, enumParam, pageSizeParam, positiveIntParam, textParam } from "../../lib/url-state";

export const SERVICE_SIGNAL_IDS = [
  "cleartext",
  "database",
  "single_host",
  "new",
  "version_spread",
] as const satisfies readonly ServiceSignal[];

export const SERVICE_SORT_COLUMNS = [
  "host_count",
  "service",
  "product",
  "version",
  "first_seen",
  "last_seen",
] as const satisfies readonly ServiceSortColumn[];

export const DEFAULT_SERVICE_SORT: ServiceSortColumn = "host_count";
export const DEFAULT_SERVICE_PAGE_SIZE = 50;
export const DEFAULT_SERVICE_ORDER = "desc";

/**
 * Search params of /services. Only non-default values appear: q (free-text
 * search), service, product, version, port (as typed), protocol, network (an
 * ID), attention, sort, order, page, size and open (the expanded row's key). Invalid
 * values fall back to the default.
 */
export const servicesSearchSchema = z.object({
  q: textParam,
  service: textParam,
  product: textParam,
  version: textParam,
  port: textParam,
  protocol: enumParam(["tcp", "udp"] as const),
  network: z.string().uuid().optional().catch(undefined),
  attention: enumParam(SERVICE_SIGNAL_IDS),
  sort: enumParam(SERVICE_SORT_COLUMNS),
  order: enumParam(["asc", "desc"] as const),
  page: positiveIntParam,
  size: pageSizeParam,
  open: textParam,
});

export type ServicesSearch = z.infer<typeof servicesSearchSchema>;

/** The params that narrow the list; changing one returns to page 1. */
const NARROWING_KEYS = [
  "q",
  "service",
  "product",
  "version",
  "port",
  "protocol",
  "network",
  "attention",
] as const satisfies readonly (keyof ServicesSearch)[];

/** Removes defaults (page 1, sort by host count, descending) and empty values. */
export function pruneServicesSearch(s: ServicesSearch): ServicesSearch {
  const defaultSort =
    (s.sort ?? DEFAULT_SERVICE_SORT) === DEFAULT_SERVICE_SORT &&
    (s.order ?? DEFAULT_SERVICE_ORDER) === DEFAULT_SERVICE_ORDER;
  return compact({
    ...s,
    sort: defaultSort ? undefined : s.sort,
    order: defaultSort ? undefined : s.order,
    size: s.size === DEFAULT_SERVICE_PAGE_SIZE ? undefined : s.size,
    page: s.page === 1 ? undefined : s.page,
    q: s.q || undefined,
    service: s.service || undefined,
    product: s.product || undefined,
    version: s.version || undefined,
    port: s.port || undefined,
    open: s.open || undefined,
  });
}

/**
 * Applies a change to the search params. A filter or sort change returns to
 * page 1 and collapses the expanded row, as does a page change.
 */
export function patchServicesSearch(
  prev: ServicesSearch,
  patch: Partial<ServicesSearch>,
): ServicesSearch {
  const next = { ...prev, ...patch };
  const narrows = NARROWING_KEYS.some((k) => k in patch) || "sort" in patch || "order" in patch;
  const resetPage = narrows || "size" in patch;
  if (resetPage && !("page" in patch)) next.page = undefined;
  if ((resetPage || "page" in patch) && !("open" in patch)) next.open = undefined;
  return pruneServicesSearch(next);
}
