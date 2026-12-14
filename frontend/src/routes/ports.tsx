import { useMemo, useState } from "react";
import { Search, X } from "lucide-react";
import { usePorts, usePortCategories, usePortHostCounts } from "../api/hooks/use-ports";
import type { PortDefinition, PortHostCount } from "../api/hooks/use-ports";
import { PaginationBar, Skeleton } from "../components";
import {
  DataTable,
  TableCard,
  TableHead,
  TableMessage,
  Td,
  Th,
} from "../components/data-table";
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
};

function CategoryBadge({ category }: { category?: string }) {
  if (!category) return null;
  const cls =
    categoryColors[category] ??
    "bg-text-muted/15 text-text-muted";
  return (
    <span
      className={cn(
        "inline-block rounded px-1.5 py-0.5 text-[11px] font-medium capitalize",
        cls,
      )}
    >
      {category}
    </span>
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
          <span className="inline-flex items-center rounded-full bg-success/15 px-2 py-0.5 text-success font-medium tabular-nums">
            {hostCount}
          </span>
        ) : (
          <span className="text-text-muted">—</span>
        )}
      </Td>
    </tr>
  );
}

// ── Page ──────────────────────────────────────────────────────────────────────

const PAGE_SIZE = 50;

export function PortsPage() {
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [category, setCategory] = useState("");
  const [protocol, setProtocol] = useState("");
  const [page, setPage] = useState(1);
  const [searchTimer, setSearchTimer] = useState<ReturnType<
    typeof setTimeout
  > | null>(null);

  const { data: categories } = usePortCategories();
  const { data: hostCountData } = usePortHostCounts();
  const { data, isLoading } = usePorts({
    search: debouncedSearch,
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
      setDebouncedSearch(value);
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

  const hasFilters = search || category || protocol;
  const ports = data?.ports ?? [];
  const total = data?.total ?? 0;
  const totalPages = data?.total_pages ?? 1;

  return (
    <div className="space-y-3">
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
              {c.charAt(0).toUpperCase() + c.slice(1)}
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
            <Th className="w-20">Port</Th>
            <Th className="w-16">Proto</Th>
            <Th className="w-36">Service</Th>
            <Th>Description</Th>
            <Th className="w-28">Category</Th>
            <Th className="w-32">OS Families</Th>
            <Th className="w-28">In your network</Th>
          </TableHead>
          <tbody>
            {isLoading ? (
              <SkeletonRows />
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
