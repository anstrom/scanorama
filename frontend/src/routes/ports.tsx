import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Search, X } from "lucide-react";
import { usePorts, usePortCategories, usePortHostCounts } from "../api/hooks/use-ports";
import type { PortDefinition, PortHostCount } from "../api/hooks/use-ports";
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
import { openPortHostsFilter } from "../lib/filter-expr";
import { controlStyles, tableStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";

// ── Skeleton rows ─────────────────────────────────────────────────────────────

function SkeletonRows() {
  return (
    <>
      {Array.from({ length: 10 }).map((_, i) => (
        <tr key={i} className={tableStyles.row}>
          <Td>
            <Skeleton className="h-3 w-12" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-10" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-24" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-48" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-20" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-16" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-10" />
          </Td>
        </tr>
      ))}
    </>
  );
}

// ── Category badge ────────────────────────────────────────────────────────────

const categoryColors: Record<string, string> = {
  web: "bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300",
  database:
    "bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-300",
  windows:
    "bg-sky-100 text-sky-700 dark:bg-sky-900/30 dark:text-sky-300",
  remote:
    "bg-yellow-100 text-yellow-700 dark:bg-yellow-900/30 dark:text-yellow-300",
  email:
    "bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300",
  messaging:
    "bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300",
  network:
    "bg-teal-100 text-teal-700 dark:bg-teal-900/30 dark:text-teal-300",
  monitoring:
    "bg-cyan-100 text-cyan-700 dark:bg-cyan-900/30 dark:text-cyan-300",
  container:
    "bg-indigo-100 text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-300",
  iot: "bg-rose-100 text-rose-700 dark:bg-rose-900/30 dark:text-rose-300",
  security:
    "bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300",
  linux:
    "bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300",
  transfer:
    "bg-lime-100 text-lime-700 dark:bg-lime-900/30 dark:text-lime-300",
  proxy:
    "bg-slate-100 text-slate-700 dark:bg-slate-700 dark:text-slate-300",
  storage:
    "bg-stone-100 text-stone-700 dark:bg-stone-800 dark:text-stone-300",
  devops:
    "bg-violet-100 text-violet-700 dark:bg-violet-900/30 dark:text-violet-300",
  virtualization:
    "bg-fuchsia-100 text-fuchsia-700 dark:bg-fuchsia-900/30 dark:text-fuchsia-300",
  "smart-home":
    "bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300",
  media:
    "bg-pink-100 text-pink-700 dark:bg-pink-900/30 dark:text-pink-300",
  camera:
    "bg-orange-100 text-orange-800 dark:bg-orange-900/40 dark:text-orange-200",
  printing:
    "bg-zinc-100 text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300",
  voip: "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-200",
  gaming:
    "bg-purple-100 text-purple-800 dark:bg-purple-900/40 dark:text-purple-200",
  other: "bg-text-muted/15 text-text-muted",
};

function categoryLabel(category: string) {
  if (category === "iot") return "IoT";
  if (category === "voip") return "VoIP";
  return category.charAt(0).toUpperCase() + category.slice(1);
}

function CategoryBadge({ category }: { category?: string }) {
  if (!category) return null;
  const cls =
    categoryColors[category] ??
    "bg-text-muted/15 text-text-muted";
  return (
    <span
      className={cn(
        "inline-block rounded px-1.5 py-0.5 text-[11px] font-medium",
        cls,
      )}
    >
      {categoryLabel(category)}
    </span>
  );
}

// ── Host-count link ───────────────────────────────────────────────────────────

function HostCountLink({ port, count }: { port: PortDefinition; count: number }) {
  // The open_port filter matches the port number on any protocol, so a UDP
  // row's link can also list hosts where only the TCP port is open.
  const title =
    port.protocol === "udp"
      ? `Show hosts with port ${port.port} open (the hosts filter matches any protocol)`
      : `Show hosts with port ${port.port} open`;
  return (
    <Link
      to="/hosts"
      search={{ filter: openPortHostsFilter(port.port) }}
      title={title}
      className="rounded-full focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
    >
      <span className="inline-flex items-center rounded-full bg-success/15 px-2 py-0.5 text-success font-medium tabular-nums hover:underline">
        {count}
      </span>
    </Link>
  );
}

// ── Row ───────────────────────────────────────────────────────────────────────

function PortRow({ port, hostCount }: { port: PortDefinition; hostCount: number }) {
  return (
    <tr className={tableStyles.row}>
      <Td className="font-mono font-medium text-text-primary tabular-nums">
        {port.port}
      </Td>
      <Td className="text-text-muted uppercase">{port.protocol}</Td>
      <Td className="font-medium text-text-primary">{port.service}</Td>
      <Td className="text-text-secondary max-w-xs">
        {port.description ?? "—"}
      </Td>
      <Td>
        <CategoryBadge category={port.category} />
      </Td>
      <Td className="text-text-muted">
        {port.os_families && port.os_families.length > 0
          ? port.os_families.join(", ")
          : "—"}
      </Td>
      <Td>
        {hostCount > 0 ? (
          <HostCountLink port={port} count={hostCount} />
        ) : (
          <span className="text-text-muted">—</span>
        )}
      </Td>
    </tr>
  );
}

// ── Page ──────────────────────────────────────────────────────────────────────

const PAGE_SIZE = 50;
type PortSort = "port" | "protocol" | "service" | "category";

export function PortsPage() {
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [category, setCategory] = useState("");
  const [protocol, setProtocol] = useState("");
  const [page, setPage] = useState(1);
  const [sortBy, setSortBy] = useState<PortSort>("port");
  const [sortOrder, setSortOrder] = useState<"asc" | "desc">("asc");
  const [searchTimer, setSearchTimer] = useState<ReturnType<
    typeof setTimeout
  > | null>(null);

  const { data: categories } = usePortCategories();
  const { data: hostCountData } = usePortHostCounts();
  const { data, isLoading, isError } = usePorts({
    search: debouncedSearch,
    sort_by: sortBy,
    sort_order: sortOrder,
    category,
    protocol,
    page,
    page_size: PAGE_SIZE,
  });

  // Build a lookup map from "port/protocol" → host count.
  const hostCountMap = useMemo(() => {
    const map = new Map<string, number>();
    (hostCountData ?? []).forEach((hc: PortHostCount) => {
      map.set(`${hc.port}/${hc.protocol}`, hc.count);
    });
    return map;
  }, [hostCountData]);

  function handleSearchChange(value: string) {
    setSearch(value);
    if (searchTimer) clearTimeout(searchTimer);
    const t = setTimeout(() => {
      setDebouncedSearch(value.trim());
      setPage(1);
    }, 300);
    setSearchTimer(t);
  }

  function handleCategoryChange(value: string) {
    setCategory(value);
    setPage(1);
  }

  function handleProtocolChange(value: string) {
    setProtocol(value);
    setPage(1);
  }

  function clearFilters() {
    setSearch("");
    setDebouncedSearch("");
    setCategory("");
    setProtocol("");
    setPage(1);
  }

  function onSort(column: PortSort) {
    setSortOrder(column === sortBy && sortOrder === "asc" ? "desc" : "asc");
    setSortBy(column);
    setPage(1);
  }

  const sortProps = { sortBy, sortOrder, onSort };
  const hasFilters = search.trim() || category || protocol;
  const ports = data?.ports ?? [];
  const total = data?.total ?? 0;
  const totalPages = data?.total_pages ?? 1;

  return (
    <div className="space-y-3">
      {/* What the catalog is for */}
      <p className="text-xs text-text-secondary">
        {"A reference catalog of well-known ports: IANA system ports plus " +
          "curated entries for common real-world services. Scanorama uses it " +
          "to name services when a banner is not recognized, to add " +
          "OS-typical ports to smart scans once a host's OS is known, and for " +
          "browsing here. \u201cIn your network\u201d counts hosts that have " +
          "been seen with that port open; click a count to list them."}
      </p>

      {/* Filters */}
      <div className={controlStyles.bar}>
        {/* Search input */}
        <div className="relative flex-1 min-w-40 max-w-sm">
          <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
          <input
            type="text"
            placeholder="Search port or service…"
            value={search}
            onChange={(e) => handleSearchChange(e.target.value)}
            className={cn(controlStyles.field, "w-full pl-8")}
            aria-label="Search ports"
          />
        </div>

        {/* Category filter */}
        <select
          value={category}
          onChange={(e) => handleCategoryChange(e.target.value)}
          className={controlStyles.field}
          aria-label="Filter by category"
        >
          <option value="">All categories</option>
          {(categories ?? []).map((c) => (
            <option key={c} value={c}>
              {categoryLabel(c)}
            </option>
          ))}
        </select>

        {/* Protocol filter */}
        <select
          value={protocol}
          onChange={(e) => handleProtocolChange(e.target.value)}
          className={controlStyles.field}
          aria-label="Filter by protocol"
        >
          <option value="">TCP + UDP</option>
          <option value="tcp">TCP only</option>
          <option value="udp">UDP only</option>
        </select>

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
            {total.toLocaleString()} entries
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
              onPrev={() => setPage((p) => Math.max(1, p - 1))}
              onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
              className="pt-2"
            />
          )
        }
      >
        <DataTable aria-label="Port definitions">
          <TableHead>
            <SortTh {...sortProps} column="port" label="Port" className="w-20" />
            <SortTh {...sortProps} column="protocol" label="Proto" className="w-16" />
            <SortTh {...sortProps} column="service" label="Service" className="w-36" />
            <Th>Description</Th>
            <SortTh {...sortProps} column="category" label="Category" className="w-28" />
            <Th className="w-32">OS Families</Th>
            <Th className="w-28">In your network</Th>
          </TableHead>
          <tbody>
            {isLoading ? (
              <SkeletonRows />
            ) : isError ? (
              <TableMessage colSpan={7} tone="danger">
                Failed to load port definitions.
              </TableMessage>
            ) : ports.length === 0 ? (
              <TableMessage colSpan={7}>
                {hasFilters
                  ? "No ports match the current filters."
                  : "No port definitions found."}
              </TableMessage>
            ) : (
              ports.map((p) => (
                <PortRow
                  key={`${p.port}-${p.protocol}`}
                  port={p}
                  hostCount={hostCountMap.get(`${p.port}/${p.protocol}`) ?? 0}
                />
              ))
            )}
          </tbody>
        </DataTable>
      </TableCard>
    </div>
  );
}
