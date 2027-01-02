import { Fragment, useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { ChevronDown, ChevronRight, Search, X } from "lucide-react";
import {
  useServices,
  useServiceHosts,
  useServiceSummary,
} from "../api/hooks/use-services";
import type {
  ServiceGroup,
  ServiceSortColumn,
  ServiceVersionSpread,
} from "../api/hooks/use-services";
import { useNetworks } from "../api/hooks/use-networks";
import { PaginationBar, Skeleton } from "../components";
import {
  DataTable,
  SortTh,
  TableCard,
  TableHead,
  TableMessage,
  Td,
  Th,
} from "../components/data-table";
import type { SortOrder } from "../components/sort-header";
import { hostDisplayName } from "../lib/identity-sources";
import { controlStyles, tableStyles } from "../lib/table-styles";
import { cn, formatAbsoluteTime, formatRelativeTime } from "../lib/utils";
import { MoreMenu } from "../components/more-menu";
import { downloadExport } from "../lib/export-url";
import { openPortsHostsFilter } from "../lib/filter-expr";
import { showPagination } from "../lib/pagination";
import { useUrlText } from "../lib/url-state";
import { hostCount } from "./hosts/host-count";
import { FilterChips, FilterPill, SignalBadge, type FilterChip } from "./services/signal-parts";
import {
  DEFAULT_SERVICE_ORDER,
  DEFAULT_SERVICE_PAGE_SIZE,
  DEFAULT_SERVICE_SORT,
  patchServicesSearch,
  type ServicesSearch,
} from "./services/search";
import { SIGNALS, SIGNAL_BY_ID } from "./services/signals";

const HOSTS_PAGE_SIZE = 100;
const NETWORKS_PAGE_SIZE = 100;
const networkPagerButton =
  "h-7 w-6 rounded border border-border text-text-secondary hover:bg-surface-raised " +
  "disabled:opacity-50 disabled:cursor-not-allowed " +
  "focus:outline-none focus-visible:ring-1 focus-visible:ring-accent";
const MAX_PORT = 65535;
const COLUMN_COUNT = 8;
/** Ports listed in a row before the rest collapse into "+N". */
const PORT_PREVIEW = 4;

// ── Helpers ───────────────────────────────────────────────────────────────────

/** Parses the port filter; undefined when empty or not a valid port. */
function parsePort(raw: string): number | undefined {
  if (!/^\d+$/.test(raw.trim())) return undefined;
  const port = Number(raw.trim());
  return port >= 1 && port <= MAX_PORT ? port : undefined;
}

function groupKey(g: ServiceGroup): string {
  return `${g.service ?? ""}|${g.product ?? ""}|${g.version ?? ""}`;
}

function SeenCell({ value }: { value?: string }) {
  if (!value) return <span className="text-text-muted">—</span>;
  return <span title={formatAbsoluteTime(value)}>{formatRelativeTime(value)}</span>;
}

/** The filters that narrow every number on the page. */
interface Scope {
  network_id?: string;
  port?: number;
  protocol?: "tcp" | "udp";
}

/** Most ports one Hosts-page filter can name (its condition limit). */
const MAX_FILTER_PORTS = 20;

/** The port numbers of a group's "port/protocol" entries, without repeats. */
function portNumbers(group: ServiceGroup): number[] {
  const numbers = (group.ports ?? [])
    .map((p) => Number.parseInt(p, 10))
    .filter((n) => Number.isInteger(n) && n >= 1 && n <= MAX_PORT);
  return [...new Set(numbers)];
}

/**
 * Opens the Hosts page filtered to hosts with the group's ports open. The
 * Hosts filter cannot match a product or version, so this also lists hosts
 * that run something else on those ports.
 */
function MatchingHostsLink({ group }: { group: ServiceGroup }) {
  const ports = portNumbers(group);
  if (ports.length === 0 || ports.length > MAX_FILTER_PORTS) return null;
  return (
    <p>
      <Link
        to="/hosts"
        search={{ filter: openPortsHostsFilter(ports) }}
        title="Lists every host with these ports open, whatever product runs on them"
        className="text-accent hover:underline focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded"
      >
        View hosts with {ports.length === 1 ? "port" : "ports"} {ports.join(", ")} open
      </Link>
      <span className="ml-2 text-text-muted">
        Matches the port number only: any product or protocol on it counts.
      </span>
    </p>
  );
}

// ── Hosts behind one group ────────────────────────────────────────────────────

function ServiceHostsPanel({ group, scope, paged = false }: { group: ServiceGroup; scope: Scope; paged?: boolean }) {
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(HOSTS_PAGE_SIZE);
  const { data, isLoading, isError } = useServiceHosts({
    ...scope,
    service: group.service ?? "",
    // Exact match, including "no product" and "no version".
    product: group.product ?? "",
    version: group.version ?? "",
    ...(paged ? { page } : {}),
    page_size: pageSize,
  });
  const hosts = data?.data ?? [];
  const total = data?.pagination?.total_items ?? hosts.length;

  if (isLoading) {
    return (
      <div className="space-y-1.5 py-1" aria-label="Loading hosts">
        <Skeleton className="h-3 w-64" />
        <Skeleton className="h-3 w-56" />
      </div>
    );
  }
  if (isError) {
    return <p className="text-danger">Failed to load the hosts for this service.</p>;
  }
  if (hosts.length === 0) {
    return <p className="text-text-muted">No host runs this service any more.</p>;
  }

  return (
    <div className="space-y-1.5">
      <MatchingHostsLink group={group} />
      <table className="w-full text-xs" aria-label={`Hosts running ${group.service}`}>
        <thead>
          <tr className="text-left text-[11px] uppercase tracking-wide text-text-muted">
            <th className="py-1 pr-4 font-medium">Host</th>
            <th className="py-1 pr-4 font-medium">Port</th>
            <th className="py-1 pr-4 font-medium">Banner</th>
            <th className="py-1 pr-4 font-medium">First seen</th>
            <th className="py-1 font-medium">Last seen</th>
          </tr>
        </thead>
        <tbody>
          {hosts.map((h) => (
            <tr key={`${h.host_id}-${h.port}-${h.protocol}`}>
              <td className="py-1 pr-4">
                <Link
                  to="/hosts"
                  search={{ hostId: h.host_id }}
                  className="font-mono text-accent hover:underline focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded"
                >
                  {h.ip_address}
                </Link>
                {hostDisplayName(h) && (
                  <span className="ml-2 text-text-secondary">{hostDisplayName(h)}</span>
                )}
                {h.status && h.status !== "up" && (
                  <span className="ml-2 text-text-muted">({h.status})</span>
                )}
              </td>
              <td className="py-1 pr-4 font-mono tabular-nums text-text-secondary">
                {h.port}/{h.protocol}
              </td>
              <td className="py-1 pr-4 font-mono text-text-secondary max-w-md truncate" title={h.banner}>
                {h.banner || "—"}
              </td>
              <td className="py-1 pr-4 text-text-secondary">
                <SeenCell value={h.first_seen} />
              </td>
              <td className="py-1 text-text-secondary">
                <SeenCell value={h.last_seen} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      {paged && showPagination(data?.pagination?.total_pages ?? 1, total) && (
        <PaginationBar page={page} pageSize={pageSize} totalPages={data?.pagination?.total_pages ?? 1}
          onPrev={() => setPage(page - 1)} onNext={() => setPage(page + 1)}
          onPageSizeChange={(size) => { setPageSize(size); setPage(1); }} />
      )}
      {!paged && total > hosts.length && (
        <p className="text-text-muted">
          Showing the first {hosts.length} of {total.toLocaleString()} ports.
        </p>
      )}
    </div>
  );
}

// ── Row ───────────────────────────────────────────────────────────────────────

function ServiceRow({
  group,
  scope,
  expanded,
  onToggle,
}: {
  group: ServiceGroup;
  scope: Scope;
  expanded: boolean;
  onToggle: () => void;
}) {
  const ports = group.ports ?? [];
  const label = [group.service, group.product, group.version]
    .filter(Boolean)
    .join(" ");
  const hostCount = group.host_count ?? 0;

  return (
    <Fragment>
      <tr className={cn(tableStyles.row, expanded && "bg-surface-raised/40")}>
        <Td className="whitespace-nowrap">
          <button
            type="button"
            onClick={onToggle}
            aria-expanded={expanded}
            aria-label={`${expanded ? "Hide" : "Show"} hosts running ${label}`}
            className="inline-flex items-center gap-1.5 font-medium text-text-primary hover:text-accent focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded"
          >
            {expanded ? (
              <ChevronDown className="h-3 w-3 shrink-0" aria-hidden />
            ) : (
              <ChevronRight className="h-3 w-3 shrink-0" aria-hidden />
            )}
            {group.service}
          </button>
          {group.category && (
            <span className="ml-2 text-[11px] text-text-muted capitalize">
              {group.category}
            </span>
          )}
        </Td>
        <Td className="text-text-primary">
          {group.product || <span className="text-text-muted">—</span>}
        </Td>
        <Td className="font-mono text-text-secondary">
          {group.version || <span className="text-text-muted">—</span>}
        </Td>
        <Td
          className="font-mono tabular-nums text-text-secondary whitespace-nowrap"
          title={ports.join(", ")}
        >
          {ports.slice(0, PORT_PREVIEW).join(", ")}
          {ports.length > PORT_PREVIEW && ` +${ports.length - PORT_PREVIEW}`}
        </Td>
        <Td>
          <span className="inline-flex items-center rounded-full bg-success/15 px-2 py-0.5 text-success font-medium tabular-nums">
            {hostCount}
          </span>
        </Td>
        <Td className="text-text-secondary">
          <SeenCell value={group.first_seen} />
        </Td>
        <Td className="text-text-secondary">
          <SeenCell value={group.last_seen} />
        </Td>
        <Td>
          <span className="inline-flex flex-wrap gap-1">
            {(group.signals ?? []).map((s) => (
              <SignalBadge key={s} signal={s} />
            ))}
          </span>
        </Td>
      </tr>
      {expanded && (
        <tr className={tableStyles.row}>
          <td colSpan={COLUMN_COUNT} className="px-3 py-2 pl-8 bg-surface-raised/20">
            <ServiceHostsPanel group={group} scope={scope} />
          </td>
        </tr>
      )}
    </Fragment>
  );
}

function SkeletonRows() {
  return (
    <>
      {Array.from({ length: 8 }).map((_, i) => (
        <tr key={i} className={tableStyles.row}>
          {Array.from({ length: COLUMN_COUNT }).map((_, j) => (
            <Td key={j}>
              <Skeleton className="h-3 w-16" />
            </Td>
          ))}
        </tr>
      ))}
    </>
  );
}

// ── Version spread ────────────────────────────────────────────────────────────

function VersionSpreadRows({ spreads, scope, open, onToggle }: {
  spreads: ServiceVersionSpread[];
  scope: Scope;
  open?: string;
  onToggle: (key: string) => void;
}) {
  return spreads.map((spread) => {
    const version = spread.versions?.find((v) => groupKey({ ...spread, version: v.version }) === open);
    return (
      <Fragment key={JSON.stringify([spread.service, spread.product])}>
        <tr className={tableStyles.row}>
          <Td>
            <span className="font-medium">{spread.service}</span>{" "}
            <span className="font-mono text-text-muted">{spread.ports?.slice(0, PORT_PREVIEW).join(", ")}</span>
          </Td>
          <Td>{spread.product}</Td>
          <Td>
            <div className="flex flex-wrap gap-1">
              {spread.versions?.map((v) => {
                const key = groupKey({ ...spread, version: v.version });
                return (
                  <button key={key} type="button" aria-expanded={open === key} onClick={() => onToggle(key)}
                    className="rounded border border-border px-1.5 py-1 text-xs hover:border-accent focus-visible:ring-1 focus-visible:ring-accent">
                    <span className="font-mono text-accent">{v.version}</span>{" "}
                    <span className="text-text-muted">{hostCount(v.host_count ?? 0)}</span>
                  </button>
                );
              })}
            </div>
          </Td>
          <Td className="tabular-nums">{spread.host_count}</Td>
          <Td className="hidden lg:table-cell"><SeenCell value={spread.last_seen} /></Td>
        </tr>
        {version && (
          <tr className={tableStyles.row}>
            <Td colSpan={5}><ServiceHostsPanel key={open} group={{ ...spread, version: version.version }} scope={scope} paged /></Td>
          </tr>
        )}
      </Fragment>
    );
  });
}

// ── Page ──────────────────────────────────────────────────────────────────────

/** Columns that read best largest or newest first. */
const DESC_FIRST: ServiceSortColumn[] = ["host_count", "first_seen", "last_seen"];

export function ServicesPage() {
  // Filters, sort, page and the expanded row live in the URL (see
  // services/search.ts), so a view can be shared and Back/Forward -- also
  // after following a host link -- bring it back. Discrete changes push a
  // history entry; typed text and expanding a row replace the current one.
  const search = useSearch({ from: "/services" });
  const navigate = useNavigate({ from: "/services" });
  const updateSearch = useCallback(
    (patch: Partial<ServicesSearch>, opts?: { replace?: boolean }) =>
      navigate({
        to: "/services",
        search: (prev: ServicesSearch) => patchServicesSearch(prev, patch),
        replace: opts?.replace ?? false,
        // Only a new page goes back to the top; a filter, sort or expanded
        // row leaves the view where it is.
        resetScroll: "page" in patch || "size" in patch,
      }),
    [navigate],
  );
  const commitSearch = useCallback((q: string) => {
    void updateSearch({ q: q || undefined }, { replace: true });
  }, [updateSearch]);
  const [searchText, setSearchText] = useUrlText(search.q ?? "", commitSearch);
  const protocol = search.protocol ?? "";
  const networkId = search.network ?? "";
  const attention = search.attention ?? "";
  const sortBy: ServiceSortColumn = search.sort ?? DEFAULT_SERVICE_SORT;
  const sortOrder: SortOrder = search.order ?? DEFAULT_SERVICE_ORDER;
  const page = search.page ?? 1;
  const pageSize = search.size ?? DEFAULT_SERVICE_PAGE_SIZE;
  const expandedKey = search.open ?? null;
  const severalVersions = attention === "version_spread";

  const port = parsePort(search.port ?? "");
  const portInvalid = Boolean(search.port && port === undefined);

  const scope: Scope = {
    network_id: networkId || undefined,
    port,
    protocol: protocol || undefined,
  };
  const summaryFilters = {
    ...scope,
    search: (search.q ?? "").trim() || undefined,
    service: (search.service ?? "").trim() || undefined,
    product: (search.product ?? "").trim() || undefined,
    version: (search.version ?? "").trim() || undefined,
  };
  const listFilters = {
    ...summaryFilters,
    attention: attention || undefined,
    sort_by: sortBy,
    sort_order: sortOrder,
  };

  const [networkPage, setNetworkPage] = useState(1);
  const [networkLabel, setNetworkLabel] = useState("");
  const { data: networksData } = useNetworks({
    page: networkPage,
    page_size: NETWORKS_PAGE_SIZE,
  });
  const networks = networksData?.data ?? [];
  const networkPages = Math.max(
    networkPage,
    networksData?.pagination?.total_pages ?? 1,
  );
  // The selected network stays selectable while another page is listed.
  const selectedOffPage =
    networkId !== "" && !networks.some((n) => n.id === networkId);
  const summary = useServiceSummary({
    ...summaryFilters,
    page: severalVersions ? page : undefined,
    page_size: severalVersions ? pageSize : 1,
  }, !portInvalid);
  const list = useServices({ ...listFilters, page, page_size: pageSize }, !portInvalid && !severalVersions);
  const { isLoading, isError } = severalVersions ? summary : list;
  const data = portInvalid ? undefined : list.data;
  const summaryData = portInvalid ? undefined : summary.data;

  function handleSort(col: ServiceSortColumn) {
    if (col === sortBy) {
      void updateSearch({ sort: col, order: sortOrder === "asc" ? "desc" : "asc" });
    } else {
      void updateSearch({ sort: col, order: DESC_FIRST.includes(col) ? "desc" : "asc" });
    }
  }

  function clearFilters() {
    setNetworkLabel("");
    // Text typed but not yet committed would come back after the reset.
    setSearchText("");
    void updateSearch({
      q: undefined,
      service: undefined,
      product: undefined,
      version: undefined,
      port: undefined,
      protocol: undefined,
      network: undefined,
      attention: undefined,
    });
  }

  function removeFilter(patch: Partial<ServicesSearch>) {
    // Text typed but not yet committed would bring the filter back.
    if ("q" in patch) setSearchText("");
    void updateSearch(patch);
  }

  // The filters as committed to the URL, each removable on its own.
  type ChipSpec = { key: string; label: string; patch: Partial<ServicesSearch> };
  const specs: Array<ChipSpec | "" | undefined> = [
    search.q && { key: "q", label: `Search: ${search.q}`, patch: { q: undefined } },
    search.service && { key: "service", label: `Service: ${search.service}`, patch: { service: undefined } },
    search.product && { key: "product", label: `Product: ${search.product}`, patch: { product: undefined } },
    search.version && { key: "version", label: `Version: ${search.version}`, patch: { version: undefined } },
    search.port && { key: "port", label: `Port: ${search.port}`, patch: { port: undefined } },
    protocol && { key: "protocol", label: `Protocol: ${protocol.toUpperCase()}`, patch: { protocol: undefined } },
    networkId && {
      key: "network",
      label: `Network: ${networks.find((n) => n.id === networkId)?.name ?? (networkLabel || "selected network")}`,
      patch: { network: undefined },
    },
  ];
  const chips: FilterChip[] = specs
    .filter((c): c is ChipSpec => !!c)
    .map((c) => ({ key: c.key, label: c.label, onRemove: () => removeFilter(c.patch) }));

  const canClearFilters = chips.length > 0 || Boolean(searchText.trim());
  const groups = data?.data ?? [];
  const total = severalVersions ? summaryData?.version_spread_total ?? 0 : data?.pagination?.total_items ?? 0;
  const totalPages = Math.max(1, severalVersions ? Math.ceil(total / pageSize) : data?.pagination?.total_pages ?? 1);
  // Clamp the page back when the result shrinks below it (a link with a page
  // past the end), replacing the entry so Back skips it.
  const loaded = severalVersions ? summaryData !== undefined : data !== undefined && !list.isPlaceholderData;
  useEffect(() => {
    if (loaded && page > totalPages) {
      void updateSearch({ page: totalPages }, { replace: true });
    }
  }, [loaded, page, totalPages, updateSearch]);
  const counts = summaryData?.attention;
  const sortProps = { sortBy, sortOrder, onSort: handleSort };

  return (
    <div className="space-y-3">
      {summaryData && (
        <p className="text-xs text-text-secondary">
          {summaryData.open_ports?.toLocaleString() ?? 0} open ports on {summaryData.hosts?.toLocaleString() ?? 0} hosts,
          with {summaryData.services?.toLocaleString() ?? 0} kinds of service and {summaryData.products?.toLocaleString() ?? 0} programs recognized.
        </p>
      )}
      {summary.isLoading && !portInvalid && <Skeleton className="h-3 w-64" />}
      {summary.isError && !portInvalid && (
        <p className="text-xs text-danger">Failed to load the service summary.</p>
      )}

      <div className={cn(controlStyles.bar, "flex-row items-center")}>
        <div className="relative min-w-48 basis-full sm:flex-1 sm:max-w-sm">
          <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
          <input
            type="text"
            placeholder="Search service, program, version or port"
            value={searchText}
            onChange={(e) => setSearchText(e.target.value)}
            className={cn(controlStyles.field, "w-full pl-8")}
            aria-label="Search services"
          />
        </div>
        <select
          value={networkId}
          onChange={(e) => {
            setNetworkLabel(e.target.selectedOptions[0]?.text ?? "");
            void updateSearch({ network: e.target.value || undefined });
          }}
          className={cn(controlStyles.field, "max-w-[40%] sm:max-w-48")}
          aria-label="Filter by network"
        >
          <option value="">All networks</option>
          {selectedOffPage && <option value={networkId}>{networkLabel}</option>}
          {networks.map((n) => (
            <option key={n.id} value={n.id}>
              {n.name} ({n.cidr})
            </option>
          ))}
        </select>
        <select
          value={protocol}
          onChange={(e) => {
            const v = e.target.value;
            void updateSearch({ protocol: v === "tcp" || v === "udp" ? v : undefined });
          }}
          className={controlStyles.field}
          aria-label="Filter by protocol"
        >
          <option value="">TCP and UDP</option>
          <option value="tcp">TCP only</option>
          <option value="udp">UDP only</option>
        </select>

        <div className="ml-auto">
          {!portInvalid && <MoreMenu items={[
            { label: "Export CSV", onSelect: () => downloadExport("/api/v1/services/export", listFilters, "csv") },
            { label: "Export JSON", onSelect: () => downloadExport("/api/v1/services/export", listFilters, "json") },
          ]} />}
        </div>
        {networkPages > 1 && (
          <span className="inline-flex items-center gap-1 text-xs text-text-muted max-sm:basis-full">
            <button
              type="button"
              aria-label="Earlier networks"
              disabled={networkPage <= 1}
              onClick={() => setNetworkPage((p) => Math.max(1, p - 1))}
              className={networkPagerButton}
            >
              ‹
            </button>
            <span className="tabular-nums">
              Networks {networkPage}/{networkPages}
            </span>
            <button
              type="button"
              aria-label="Later networks"
              disabled={networkPage >= networkPages}
              onClick={() => setNetworkPage((p) => Math.min(networkPages, p + 1))}
              className={networkPagerButton}
            >
              ›
            </button>
          </span>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Service labels">
        <FilterPill label="All" count={counts?.all} active={!attention}
          onClick={() => void updateSearch({ attention: undefined })} />
        {SIGNALS.map((signal) => (
          <FilterPill key={signal.id} label={signal.label} active={attention === signal.id}
            count={signal.id === "version_spread" ? summaryData?.version_spread_total : counts?.[signal.id]}
            onClick={() => void updateSearch({ attention: attention === signal.id ? undefined : signal.id })} />
        ))}
      </div>
      {attention && <p className="text-xs text-text-secondary">{SIGNAL_BY_ID.get(attention)?.description}</p>}
      {canClearFilters && (
        <div className="flex flex-wrap items-center gap-2">
          <FilterChips chips={chips} />
          <button
            type="button"
            onClick={clearFilters}
            className="flex items-center gap-1 h-7 px-2 rounded text-xs text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
          >
            <X className="h-3 w-3" />
            Clear filters
          </button>
        </div>
      )}

      <TableCard
        footer={
          showPagination(totalPages, total) && (
            <PaginationBar
              page={page}
              pageSize={pageSize}
              onPageSizeChange={(size) => void updateSearch({ size })}
              totalPages={totalPages}
              onPrev={() => void updateSearch({ page: Math.max(1, page - 1) })}
              onNext={() => void updateSearch({ page: Math.min(totalPages, page + 1) })}
              className="pt-2"
            />
          )
        }
      >
        {severalVersions && !portInvalid ? (
          <DataTable aria-label="Several versions">
            <TableHead>
              <Th>Service</Th><Th>Program</Th><Th>Versions</Th><Th>Hosts</Th>
              <Th className="hidden lg:table-cell">Last seen</Th>
            </TableHead>
            <tbody>
              {isLoading ? <TableMessage colSpan={5}><Skeleton className="h-3 w-64" /></TableMessage>
                : isError ? <TableMessage colSpan={5} tone="danger">Failed to load services.</TableMessage>
                : !summaryData?.version_spread?.length ? <TableMessage colSpan={5}>No programs with several versions match these filters.</TableMessage>
                : <VersionSpreadRows spreads={summaryData.version_spread} scope={scope} open={search.open}
                    onToggle={(key) => void updateSearch({ open: search.open === key ? undefined : key }, { replace: true })} />}
            </tbody>
          </DataTable>
        ) : (
        <DataTable aria-label="Services">
          <TableHead>
            <SortTh label="Service" column="service" {...sortProps} />
            <SortTh label="Product" column="product" {...sortProps} />
            <SortTh label="Version" column="version" {...sortProps} />
            <Th>Ports</Th>
            <SortTh label="Hosts" column="host_count" {...sortProps} className="w-20" />
            <SortTh label="First seen" column="first_seen" {...sortProps} />
            <SortTh label="Last seen" column="last_seen" {...sortProps} />
            <Th>Signals</Th>
          </TableHead>
          <tbody>
            {portInvalid ? (
              <TableMessage colSpan={COLUMN_COUNT} tone="danger">
                Invalid port filter: enter a number from 1 to {MAX_PORT}. No
                results are shown until it is removed.
              </TableMessage>
            ) : isLoading ? (
              <SkeletonRows />
            ) : isError ? (
              <TableMessage colSpan={COLUMN_COUNT} tone="danger">
                Failed to load services.
              </TableMessage>
            ) : groups.length === 0 ? (
              <TableMessage colSpan={COLUMN_COUNT}>
                {chips.length > 0 || attention ? (
                  "No services match the current filters."
                ) : (
                  "No open services recorded yet. Run a scan to fill the inventory."
                )}
              </TableMessage>
            ) : (
              groups.map((g) => {
                const key = groupKey(g);
                return (
                  <ServiceRow
                    key={key}
                    group={g}
                    scope={scope}
                    expanded={expandedKey === key}
                    onToggle={() =>
                      void updateSearch(
                        { open: expandedKey === key ? undefined : key },
                        { replace: true },
                      )
                    }
                  />
                );
              })
            )}
          </tbody>
        </DataTable>
        )}
      </TableCard>
    </div>
  );
}
