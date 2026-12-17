import { Fragment, useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import { ChevronDown, ChevronRight, Search, X } from "lucide-react";
import {
  useServices,
  useServiceHosts,
  useServiceSummary,
} from "../api/hooks/use-services";
import type {
  ServiceGroup,
  ServiceSignal,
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
import { controlStyles, tableStyles } from "../lib/table-styles";
import { cn, formatAbsoluteTime, formatRelativeTime } from "../lib/utils";

const PAGE_SIZE = 50;
const HOSTS_PAGE_SIZE = 100;
const NETWORKS_PAGE_SIZE = 100;
const networkPagerButton =
  "h-7 w-6 rounded border border-border text-text-secondary hover:bg-surface-raised " +
  "disabled:opacity-50 disabled:cursor-not-allowed " +
  "focus:outline-none focus-visible:ring-1 focus-visible:ring-accent";
const DEBOUNCE_MS = 300;
const MAX_PORT = 65535;
const COLUMN_COUNT = 8;
/** Version spreads shown before "Show all". */
const SPREAD_PREVIEW = 4;
/** Ports listed in a row before the rest collapse into "+N". */
const PORT_PREVIEW = 4;

// ── Attention signals ─────────────────────────────────────────────────────────

interface SignalMeta {
  id: ServiceSignal;
  label: string;
  description: string;
  tone: string;
}

const SIGNALS: SignalMeta[] = [
  {
    id: "cleartext",
    label: "Cleartext access",
    description:
      "Remote access or file transfer without encryption: telnet, ftp, tftp, rlogin, rsh, rexec and VNC.",
    tone: "bg-danger/15 text-danger",
  },
  {
    id: "database",
    label: "Databases",
    description:
      "Services on ports the Port Database files under databases, reachable over the network.",
    tone: "bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-300",
  },
  {
    id: "single_host",
    label: "Single host",
    description:
      "Service names that run on exactly one host: outliers worth a look.",
    tone: "bg-warning/15 text-warning",
  },
  {
    id: "new",
    label: "New in 7 days",
    description:
      "First seen open in the last 7 days on a host that had been scanned before. " +
      "Ports that a wider scan profile covers for the first time count too.",
    tone: "bg-accent/15 text-accent",
  },
  {
    id: "version_spread",
    label: "Version spread",
    description: "Products that run in three or more versions.",
    tone: "bg-text-muted/15 text-text-secondary",
  },
];

const SIGNAL_BY_ID = new Map<string, SignalMeta>(
  SIGNALS.map((s) => [s.id, s]),
);

function SignalBadge({ signal }: { signal: string }) {
  const meta = SIGNAL_BY_ID.get(signal);
  return (
    <span
      title={meta?.description}
      className={cn(
        "inline-block rounded px-1.5 py-0.5 text-[11px] font-medium whitespace-nowrap",
        meta?.tone ?? "bg-text-muted/15 text-text-muted",
      )}
    >
      {meta?.label ?? signal}
    </span>
  );
}

// ── Helpers ───────────────────────────────────────────────────────────────────

function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delayMs);
    return () => clearTimeout(timer);
  }, [value, delayMs]);
  return debounced;
}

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
                {h.hostname && (
                  <span className="ml-2 text-text-secondary">{h.hostname}</span>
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
                  {s.service} · {versions.length} versions on {s.host_count ?? 0}{" "}
                  hosts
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

interface TextFilters {
  search: string;
  service: string;
  product: string;
  version: string;
  port: string;
}

const EMPTY_TEXT: TextFilters = {
  search: "",
  service: "",
  product: "",
  version: "",
  port: "",
};

/** Columns that read best largest or newest first. */
const DESC_FIRST: ServiceSortColumn[] = ["host_count", "first_seen", "last_seen"];

export function ServicesPage() {
  const [text, setText] = useState<TextFilters>(EMPTY_TEXT);
  const [protocol, setProtocol] = useState<"" | "tcp" | "udp">("");
  const [networkId, setNetworkId] = useState("");
  const [attention, setAttention] = useState<ServiceSignal | "">("");
  const [sortBy, setSortBy] = useState<ServiceSortColumn>("host_count");
  const [sortOrder, setSortOrder] = useState<SortOrder>("desc");
  const [page, setPage] = useState(1);
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const [drillNotice, setDrillNotice] = useState("");

  const debounced = useDebouncedValue(text, DEBOUNCE_MS);
  const port = parsePort(debounced.port);
  const portInvalid = text.port.trim() !== "" && parsePort(text.port) === undefined;

  const scope: Scope = {
    network_id: networkId || undefined,
    port,
    protocol: protocol || undefined,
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
  const summary = useServiceSummary(scope, !portInvalid);
  const list = useServices(
    {
      ...scope,
      search: debounced.search.trim() || undefined,
      service: debounced.service.trim() || undefined,
      product: debounced.product.trim() || undefined,
      version: debounced.version.trim() || undefined,
      attention: attention || undefined,
      sort_by: sortBy,
      sort_order: sortOrder,
      page,
      page_size: PAGE_SIZE,
    },
    !portInvalid,
  );
  const { isLoading, isError } = list;
  // While the port is invalid nothing from the (unfiltered) cache is shown.
  const data = portInvalid ? undefined : list.data;
  const summaryData = portInvalid ? undefined : summary.data;

  function changeText(patch: Partial<TextFilters>) {
    setText((t) => ({ ...t, ...patch }));
    setPage(1);
    setExpandedKey(null);
  }

  // A version-spread click replaces the filters that would hide the chosen
  // version (the attention chip and the free-text search) and says so.
  function drillDown(service: string, product: string, version: string) {
    const cleared: string[] = [];
    // The version_spread chip cannot hide a version from the strip, so it stays.
    if (attention && attention !== "version_spread") {
      cleared.push(
        `"${SIGNAL_BY_ID.get(attention)?.label ?? attention}" attention filter`,
      );
      setAttention("");
    }
    if (text.search.trim()) {
      cleared.push("search");
    }
    setDrillNotice(
      cleared.length > 0
        ? `Cleared the ${cleared.join(" and ")} so ${product} ${version} is listed.`
        : "",
    );
    changeText({ service, product, version, search: "" });
  }

  function resetPaging() {
    setPage(1);
    setExpandedKey(null);
  }

  function handleSort(col: ServiceSortColumn) {
    if (col === sortBy) {
      setSortOrder((o) => (o === "asc" ? "desc" : "asc"));
    } else {
      setSortBy(col);
      setSortOrder(DESC_FIRST.includes(col) ? "desc" : "asc");
    }
    resetPaging();
  }

  function clearFilters() {
    setDrillNotice("");
    setText(EMPTY_TEXT);
    setProtocol("");
    setNetworkId("");
    setNetworkLabel("");
    setAttention("");
    resetPaging();
  }

  const hasFilters =
    Object.values(text).some((v) => v !== "") ||
    protocol !== "" ||
    networkId !== "" ||
    attention !== "";
  const groups = data?.data ?? [];
  const total = data?.pagination?.total_items ?? 0;
  const totalPages = Math.max(1, data?.pagination?.total_pages ?? 1);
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

      {/* Attention filters */}
      <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Attention filters">
        <span className="text-xs text-text-muted mr-1">Needs attention:</span>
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
                setAttention(active ? "" : s.id);
                setDrillNotice("");
                resetPaging();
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
            value={text.search}
            onChange={(e) => {
              setDrillNotice("");
              changeText({ search: e.target.value });
            }}
            className={cn(controlStyles.field, "w-full pl-8")}
            aria-label="Search services"
          />
        </div>
        <input
          type="text"
          placeholder="Service"
          title="Exact service name, for example ssh"
          value={text.service}
          onChange={(e) => changeText({ service: e.target.value })}
          className={cn(controlStyles.field, "w-24")}
          aria-label="Filter by service name"
        />
        <input
          type="text"
          placeholder="Product"
          value={text.product}
          onChange={(e) => changeText({ product: e.target.value })}
          className={cn(controlStyles.field, "w-28")}
          aria-label="Filter by product"
        />
        <input
          type="text"
          placeholder="Version"
          value={text.version}
          onChange={(e) => changeText({ version: e.target.value })}
          className={cn(controlStyles.field, "w-24")}
          aria-label="Filter by version"
        />
        <input
          type="text"
          inputMode="numeric"
          placeholder="Port"
          value={text.port}
          onChange={(e) => changeText({ port: e.target.value })}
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
            setProtocol(e.target.value as "" | "tcp" | "udp");
            resetPaging();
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
            setNetworkId(e.target.value);
            setNetworkLabel(e.target.selectedOptions[0]?.text ?? "");
            resetPaging();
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

        {total > 0 && (
          <span className="sm:ml-auto text-xs text-text-muted tabular-nums">
            {total.toLocaleString()} {total === 1 ? "entry" : "entries"}
          </span>
        )}
      </div>

      {/* Table */}
      <TableCard
        footer={
          totalPages > 1 && (
            <PaginationBar
              page={page}
              totalPages={totalPages}
              onPrev={() => {
                setPage((p) => Math.max(1, p - 1));
                setExpandedKey(null);
              }}
              onNext={() => {
                setPage((p) => Math.min(totalPages, p + 1));
                setExpandedKey(null);
              }}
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
                {hasFilters
                  ? "No services match the current filters."
                  : "No open services recorded yet. Run a scan to fill the inventory."}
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
                      setExpandedKey((k) => (k === key ? null : key))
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
