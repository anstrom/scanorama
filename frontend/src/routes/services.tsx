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
import { PaginationBar, Skeleton, StatCard } from "../components";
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
import { ExportButton } from "../components/export-button";
import { openPortsHostsFilter } from "../lib/filter-expr";
import { showPagination } from "../lib/pagination";
import { useUrlText } from "../lib/url-state";
import { hostCount } from "./hosts/host-count";
import { FilterChips, SignalBadge, SignalHelp, type FilterChip } from "./services/signal-parts";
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
/** Version spreads shown before "Show all". */
const SPREAD_PREVIEW = 4;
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

function ServiceHostsPanel({ group, scope }: { group: ServiceGroup; scope: Scope }) {
  const { data, isLoading, isError } = useServiceHosts({
    ...scope,
    service: group.service ?? "",
    // Exact match, including "no product" and "no version".
    product: group.product ?? "",
    version: group.version ?? "",
    page_size: HOSTS_PAGE_SIZE,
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
      {total > hosts.length && (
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

function VersionSpreadStrip({
  spreads,
  onSelect,
}: {
  spreads: ServiceVersionSpread[];
  onSelect: (service: string, product: string, version: string) => void;
}) {
  const [showAll, setShowAll] = useState(false);
  if (spreads.length === 0) return null;
  const visible = showAll ? spreads : spreads.slice(0, SPREAD_PREVIEW);

  return (
    <section
      aria-label="Version spread"
      className="bg-surface rounded-lg border border-border p-3 space-y-2"
    >
      <div className="flex items-baseline justify-between gap-2">
        <h2 className="text-xs font-medium text-text-primary">Version spread</h2>
        <p className="text-[11px] text-text-muted">
          Products running in more than one version, oldest first. Click a
          version to list it.
        </p>
      </div>
      <ul className="space-y-1.5">
        {visible.map((s) => {
          const versions = s.versions ?? [];
          return (
            <li
              key={`${s.service}|${s.product}`}
              className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs"
            >
              <span className="w-56 shrink-0 truncate">
                <span className="font-medium text-text-primary">{s.product}</span>
                <span className="ml-1.5 text-text-muted">
                  {s.service} · {versions.length} versions on {hostCount(s.host_count ?? 0)}
                </span>
              </span>
              <span className="flex flex-wrap gap-1">
                {versions.map((v) => (
                  <button
                    key={v.version}
                    type="button"
                    onClick={() =>
                      onSelect(s.service ?? "", s.product ?? "", v.version ?? "")
                    }
                    title={`${s.product} ${v.version} on ${v.host_count} host${v.host_count === 1 ? "" : "s"}`}
                    className="rounded border border-border px-1.5 py-0.5 font-mono text-[11px] text-text-secondary hover:border-accent hover:text-text-primary focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
                  >
                    {v.version}
                    <span className="ml-1 text-text-muted">×{v.host_count}</span>
                  </button>
                ))}
              </span>
            </li>
          );
        })}
      </ul>
      {spreads.length > SPREAD_PREVIEW && (
        <button
          type="button"
          onClick={() => setShowAll((v) => !v)}
          className="text-[11px] text-accent hover:underline focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded"
        >
          {showAll ? "Show fewer" : `Show all ${spreads.length} products`}
        </button>
      )}
    </section>
  );
}

// ── Page ──────────────────────────────────────────────────────────────────────

/** Columns that read best largest or newest first. */
const DESC_FIRST: ServiceSortColumn[] = ["host_count", "first_seen", "last_seen"];

type TextParam = "q" | "service" | "product" | "version" | "port";

/** An input's text for one search param, committed to the URL once typing pauses. */
function useTextParam(
  key: TextParam,
  value: string,
  updateSearch: (patch: Partial<ServicesSearch>, opts?: { replace?: boolean }) => unknown,
) {
  const commit = useCallback(
    (v: string) => void updateSearch({ [key]: v || undefined }, { replace: true }),
    [key, updateSearch],
  );
  return useUrlText(value, commit);
}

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
  const [searchText, setSearchText] = useTextParam("q", search.q ?? "", updateSearch);
  const [serviceText, setServiceText] = useTextParam("service", search.service ?? "", updateSearch);
  const [productText, setProductText] = useTextParam("product", search.product ?? "", updateSearch);
  const [versionText, setVersionText] = useTextParam("version", search.version ?? "", updateSearch);
  const [portText, setPortText] = useTextParam("port", search.port ?? "", updateSearch);
  const protocol = search.protocol ?? "";
  const networkId = search.network ?? "";
  const attention = search.attention ?? "";
  const sortBy: ServiceSortColumn = search.sort ?? DEFAULT_SERVICE_SORT;
  const sortOrder: SortOrder = search.order ?? DEFAULT_SERVICE_ORDER;
  const page = search.page ?? 1;
  const pageSize = search.size ?? DEFAULT_SERVICE_PAGE_SIZE;
  const expandedKey = search.open ?? null;
  const [drillNotice, setDrillNotice] = useState("");

  const port = parsePort(search.port ?? "");
  const portInvalid = portText.trim() !== "" && parsePort(portText) === undefined;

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
  const summary = useServiceSummary(summaryFilters, !portInvalid);
  const list = useServices({ ...listFilters, page, page_size: pageSize }, !portInvalid);
  const { isLoading, isError } = list;
  // While the port is invalid nothing from the (unfiltered) cache is shown.
  const data = portInvalid ? undefined : list.data;
  const summaryData = portInvalid ? undefined : summary.data;

  // A version-spread click replaces the filters that would hide the chosen
  // version (the attention chip and the free-text search) and says so.
  function drillDown(service: string, product: string, version: string) {
    const cleared: string[] = [];
    // The version_spread chip cannot hide a version from the strip, so it stays.
    const dropAttention = attention !== "" && attention !== "version_spread";
    if (dropAttention) {
      cleared.push(
        `"${SIGNAL_BY_ID.get(attention)?.label ?? attention}" filter`,
      );
    }
    if (searchText.trim()) {
      cleared.push("search");
    }
    setDrillNotice(
      cleared.length > 0
        ? `Cleared the ${cleared.join(" and ")} so ${product} ${version} is listed.`
        : "",
    );
    // Also drop text typed but not yet committed, which would come back.
    setSearchText("");
    setServiceText(service);
    setProductText(product);
    setVersionText(version);
    void updateSearch({
      service,
      product,
      version,
      q: undefined,
      ...(dropAttention ? { attention: undefined } : {}),
    });
  }

  function handleSort(col: ServiceSortColumn) {
    if (col === sortBy) {
      void updateSearch({ sort: col, order: sortOrder === "asc" ? "desc" : "asc" });
    } else {
      void updateSearch({ sort: col, order: DESC_FIRST.includes(col) ? "desc" : "asc" });
    }
  }

  function clearFilters() {
    setDrillNotice("");
    setNetworkLabel("");
    // Text typed but not yet committed would come back after the reset.
    for (const set of [setSearchText, setServiceText, setProductText, setVersionText, setPortText]) {
      set("");
    }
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
    setDrillNotice("");
    // Text typed but not yet committed would bring the filter back.
    const texts = { q: setSearchText, service: setServiceText, product: setProductText, version: setVersionText, port: setPortText };
    for (const [key, set] of Object.entries(texts)) {
      if (key in patch) set("");
    }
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
    attention && {
      key: "attention",
      label: SIGNAL_BY_ID.get(attention)?.label ?? attention,
      patch: { attention: undefined },
    },
  ];
  const chips: FilterChip[] = specs
    .filter((c): c is ChipSpec => !!c)
    .map((c) => ({ key: c.key, label: c.label, onRemove: () => removeFilter(c.patch) }));

  const hasFilters = chips.length > 0 || portText !== "";
  const groups = data?.data ?? [];
  const total = data?.pagination?.total_items ?? 0;
  const totalPages = Math.max(1, data?.pagination?.total_pages ?? 1);
  // Clamp the page back when the result shrinks below it (a link with a page
  // past the end), replacing the entry so Back skips it.
  const loaded = data !== undefined && !list.isPlaceholderData;
  useEffect(() => {
    if (loaded && page > totalPages) {
      void updateSearch({ page: totalPages }, { replace: true });
    }
  }, [loaded, page, totalPages, updateSearch]);
  const counts = summaryData?.attention;
  const sortProps = { sortBy, sortOrder, onSort: handleSort };

  return (
    <div className="space-y-3">
      <p className="text-xs text-text-secondary">
        {"Every service that is open on the network right now, grouped by " +
          "service, product and version. Only the latest state of each host " +
          "and port counts, so a port that has closed is not listed. Product " +
          "and version come from service detection or the port's banner. " +
          "Expand a row to see the hosts running it."}
      </p>

      {/* Totals */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <StatCard label="Open ports" value={portInvalid ? "—" : (summaryData?.open_ports ?? 0)} loading={summary.isLoading && !portInvalid} />
        <StatCard label="Hosts with open ports" value={portInvalid ? "—" : (summaryData?.hosts ?? 0)} loading={summary.isLoading && !portInvalid} />
        <StatCard label="Services" value={portInvalid ? "—" : (summaryData?.services ?? 0)} loading={summary.isLoading && !portInvalid} />
        <StatCard label="Products identified" value={portInvalid ? "—" : (summaryData?.products ?? 0)} loading={summary.isLoading && !portInvalid} />
      </div>
      {summary.isError && !portInvalid && (
        <p className="text-xs text-danger">Failed to load the service summary.</p>
      )}

      {/* Service filters */}
      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-labelledby="service-filter-label">
        <span id="service-filter-label" className="text-xs text-text-muted mr-1">Show only:</span>
        {SIGNALS.map((s) => {
          const active = attention === s.id;
          const count = counts?.[s.id];
          return (
            <button
              key={s.id}
              type="button"
              aria-pressed={active}
              title={s.description}
              onClick={() => {
                setDrillNotice("");
                void updateSearch({ attention: active ? undefined : s.id });
              }}
              className={cn(
                "h-7 px-2.5 rounded-full border text-xs transition-colors",
                "focus:outline-none focus-visible:ring-1 focus-visible:ring-accent",
                active
                  ? "border-accent bg-accent/15 text-text-primary"
                  : "border-border text-text-secondary hover:text-text-primary hover:bg-surface-raised",
              )}
            >
              {s.label}{" "}
              {count !== undefined && (
                <span className="ml-0.5 tabular-nums text-text-muted">{count}</span>
              )}
            </button>
          );
        })}
      </div>
      <SignalHelp />

      <VersionSpreadStrip
        spreads={summaryData?.version_spread ?? []}
        onSelect={drillDown}
      />
      <p role="status" className="text-xs text-text-secondary empty:hidden">
        {drillNotice}
      </p>

      {/* Filters */}
      <div className={controlStyles.bar}>
        <div className="relative flex-1 min-w-40 max-w-xs">
          <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
          <input
            type="text"
            placeholder="Search service, product or version…"
            value={searchText}
            onChange={(e) => {
              setDrillNotice("");
              setSearchText(e.target.value);
            }}
            className={cn(controlStyles.field, "w-full pl-8")}
            aria-label="Search services"
          />
        </div>
        <input
          type="text"
          placeholder="Service"
          title="Exact service name, for example ssh"
          value={serviceText}
          onChange={(e) => setServiceText(e.target.value)}
          className={cn(controlStyles.field, "w-24")}
          aria-label="Filter by service name"
        />
        <input
          type="text"
          placeholder="Product"
          value={productText}
          onChange={(e) => setProductText(e.target.value)}
          className={cn(controlStyles.field, "w-28")}
          aria-label="Filter by product"
        />
        <input
          type="text"
          placeholder="Version"
          value={versionText}
          onChange={(e) => setVersionText(e.target.value)}
          className={cn(controlStyles.field, "w-24")}
          aria-label="Filter by version"
        />
        <input
          type="text"
          inputMode="numeric"
          placeholder="Port"
          value={portText}
          onChange={(e) => setPortText(e.target.value)}
          aria-invalid={portInvalid}
          title={portInvalid ? `Enter a port between 1 and ${MAX_PORT}` : undefined}
          className={cn(controlStyles.field, "w-20", portInvalid && "border-danger")}
          aria-label="Filter by port"
        />
        {portInvalid && (
          <span role="alert" className="text-xs text-danger">
            Port must be a number from 1 to {MAX_PORT}.
          </span>
        )}
        <select
          value={protocol}
          onChange={(e) => {
            const v = e.target.value;
            void updateSearch({ protocol: v === "tcp" || v === "udp" ? v : undefined });
          }}
          className={controlStyles.field}
          aria-label="Filter by protocol"
        >
          <option value="">TCP + UDP</option>
          <option value="tcp">TCP only</option>
          <option value="udp">UDP only</option>
        </select>
        <select
          value={networkId}
          onChange={(e) => {
            setNetworkLabel(e.target.selectedOptions[0]?.text ?? "");
            void updateSearch({ network: e.target.value || undefined });
          }}
          className={cn(controlStyles.field, "max-w-48")}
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
        {networkPages > 1 && (
          <span className="inline-flex items-center gap-1 text-xs text-text-muted">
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

        {hasFilters && (
          <button
            type="button"
            onClick={clearFilters}
            className="flex items-center gap-1 h-7 px-2 rounded text-xs text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
          >
            <X className="h-3 w-3" />
            Clear filters
          </button>
        )}

        <div className="flex items-center gap-3 sm:ml-auto">
          {total > 0 && (
            <span className="text-xs text-text-muted tabular-nums">
              {total.toLocaleString()} {total === 1 ? "entry" : "entries"}
            </span>
          )}
          {/* With an invalid port the list is hidden, so there is nothing to export. */}
          {!portInvalid && (
            <ExportButton
              basePath="/api/v1/services/export"
              params={listFilters}
            />
          )}
        </div>
      </div>
      <FilterChips chips={chips} />

      {/* Table */}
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
                results are shown until it is fixed.
              </TableMessage>
            ) : isLoading ? (
              <SkeletonRows />
            ) : isError ? (
              <TableMessage colSpan={COLUMN_COUNT} tone="danger">
                Failed to load services.
              </TableMessage>
            ) : groups.length === 0 ? (
              <TableMessage colSpan={COLUMN_COUNT}>
                {hasFilters ? (
                  <>
                    No services match the current filters.{" "}
                    <button type="button" onClick={clearFilters} className="text-accent hover:underline">
                      Clear filters
                    </button>
                  </>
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
      </TableCard>
    </div>
  );
}
