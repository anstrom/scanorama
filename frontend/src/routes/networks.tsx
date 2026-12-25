import { useState, useCallback, useRef, useMemo } from "react";
import { Plus } from "lucide-react";
import { SortHeader } from "../components/sort-header";
import type { SortOrder } from "../components/sort-header";
import { Button } from "../components/button";
import { useNetwork, useNetworks } from "../api/hooks/use-networks";
import { PaginationBar } from "../components";
import { TableMessage } from "../components/data-table";
import { AddNetworkModal } from "../components/add-network-modal";
import { formatRelativeTime, cn } from "../lib/utils";
import { useCan } from "../lib/permissions";
import { usePageClamp } from "../hooks/use-page-clamp";
import {
  DISCOVERY_METHOD_LABELS,
  type NetworkResponse,
  PAGE_SIZE,
} from "./networks/constants";
import { DiscoverySection } from "./networks/discovery-section";
import { DNSZonesSection } from "./networks/dns-zones-section";
import { NetworkDetailPanel } from "./networks/network-detail-panel";
import { SchedulesSection } from "./networks/schedules-section";
import { NetworkActiveBadge, NetworkSkeletonRows } from "./networks/shared";

// ── Networks page ─────────────────────────────────────────────────────────────

export function NetworksPage() {
  const [page, setPage] = useState(1);
  const [showInactive, setShowInactive] = useState(false);
  const [nameSearch, setNameSearch] = useState("");
  const [debouncedName, setDebouncedName] = useState("");
  const [sortBy, setSortBy] = useState("cidr");
  const [sortOrder, setSortOrder] = useState<SortOrder>("asc");
  const [selectedNetwork, setSelectedNetwork] =
    useState<NetworkResponse | null>(null);
  const [showAddNetwork, setShowAddNetwork] = useState(false);
  const { data: networkDetails } = useNetwork(selectedNetwork?.id ?? "");
  const canAddNetwork = useCan("POST", "/networks");

  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const handleSort = useCallback(
    (column: string) => {
      if (sortBy === column) {
        setSortOrder((o) => (o === "asc" ? "desc" : "asc"));
      } else {
        setSortBy(column);
        setSortOrder("asc");
      }
    },
    [sortBy],
  );

  const handleNameInput = useCallback((value: string) => {
    setNameSearch(value);
    if (debounceRef.current) clearTimeout(debounceRef.current);
    debounceRef.current = setTimeout(() => {
      setDebouncedName(value);
      setPage(1);
    }, 300);
  }, []);

  const queryParams = {
    page,
    page_size: PAGE_SIZE,
    ...(showInactive ? { show_inactive: true } : {}),
    ...(debouncedName.trim() ? { name: debouncedName.trim() } : {}),
  };

  const { data, isLoading, isFetching, isError } = useNetworks(queryParams);
  usePageClamp(page, setPage, { data, isFetching });
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 1;

  const sortedNetworks = useMemo(() => {
    const raw = data?.data ?? [];
    if (!sortBy) return raw;
    return [...raw].sort((a, b) => {
      const aVal = a[sortBy as keyof typeof a] ?? "";
      const bVal = b[sortBy as keyof typeof b] ?? "";
      const cmp = String(aVal).localeCompare(String(bVal), undefined, {
        numeric: true,
      });
      return sortOrder === "asc" ? cmp : -cmp;
    });
  }, [data, sortBy, sortOrder]);

  function handleShowInactiveChange(checked: boolean) {
    setShowInactive(checked);
    setPage(1);
  }

  return (
    <div className="flex flex-col gap-6 h-full">
      {/* ── Networks section ─────────────────────────────────────────── */}
      <div className="flex flex-col gap-4">
        {/* Toolbar */}
        <div className="flex items-center gap-3 flex-wrap">
          <div className="relative flex-1 min-w-48 max-w-64">
            <input
              type="text"
              value={nameSearch}
              onChange={(e) => handleNameInput(e.target.value)}
              placeholder="Search by name…"
              aria-label="Search networks"
              className={cn(
                "w-full pl-3 pr-3 py-1.5 text-xs rounded border border-border",
                "bg-surface text-text-primary placeholder:text-text-muted",
                "focus:outline-none focus:ring-1 focus:ring-border",
              )}
            />
          </div>

          <label className="flex items-center gap-2 text-xs text-text-secondary cursor-pointer select-none">
            <input
              type="checkbox"
              checked={showInactive}
              onChange={(e) => handleShowInactiveChange(e.target.checked)}
              aria-label="Show inactive networks"
              className="h-3.5 w-3.5 rounded border-border accent-accent"
            />
            Show inactive
          </label>

          <div className="flex-1" />

          {canAddNetwork && (
            <Button
              onClick={() => setShowAddNetwork(true)}
              className="text-xs h-7 px-3"
            >
              <Plus className="h-3 w-3 mr-1" />
              Add network
            </Button>
          )}
        </div>

        {/* Table */}
        <div className="overflow-auto rounded border border-border">
          <table className="w-full text-xs border-collapse min-w-160">
            <thead>
              <tr className="bg-surface-raised border-b border-border text-left">
                <SortHeader
                  label="Name"
                  column="name"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                  className="px-4 py-2.5"
                />
                <SortHeader
                  label="CIDR"
                  column="cidr"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                  className="px-4 py-2.5"
                />
                <SortHeader
                  label="Hosts"
                  column="host_count"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                  className="px-4 py-2.5 text-right"
                />
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap text-right">
                  Active
                </th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                  Discovery
                </th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                  Status
                </th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                  Last Discovery
                </th>
              </tr>
            </thead>
            <tbody>
              {isLoading ? (
                <NetworkSkeletonRows />
              ) : isError && sortedNetworks.length === 0 ? (
                <TableMessage colSpan={7} tone="danger">
                  Failed to load networks.
                </TableMessage>
              ) : sortedNetworks.length === 0 ? (
                <tr>
                  <td
                    colSpan={7}
                    className="px-4 py-10 text-center text-text-muted"
                  >
                    No networks found.
                  </td>
                </tr>
              ) : (
                sortedNetworks.map((network) => (
                  <tr
                    key={network.id}
                    onClick={() =>
                      setSelectedNetwork(
                        selectedNetwork?.id === network.id ? null : network,
                      )
                    }
                    className={cn(
                      "border-b border-border cursor-pointer transition-colors",
                      "hover:bg-surface-raised",
                      selectedNetwork?.id === network.id && "bg-accent/8",
                    )}
                  >
                    <td className="px-4 py-2.5 text-text-primary font-medium truncate max-w-45">
                      {network.name ?? "—"}
                    </td>
                    <td className="px-4 py-2.5 font-mono text-text-secondary whitespace-nowrap">
                      {network.cidr ?? "—"}
                    </td>
                    <td className="px-4 py-2.5 text-text-secondary text-right tabular-nums">
                      {network.host_count != null ? network.host_count : "—"}
                    </td>
                    <td className="px-4 py-2.5 text-text-secondary text-right tabular-nums">
                      {network.active_host_count != null
                        ? network.active_host_count
                        : "—"}
                    </td>
                    <td className="px-4 py-2.5 text-text-secondary">
                      {network.discovery_method
                        ? (DISCOVERY_METHOD_LABELS[network.discovery_method] ??
                          network.discovery_method)
                        : "—"}
                    </td>
                    <td className="px-4 py-2.5">
                      <NetworkActiveBadge active={network.is_active ?? false} />
                    </td>
                    <td className="px-4 py-2.5 text-text-muted whitespace-nowrap">
                      {network.last_discovery
                        ? formatRelativeTime(network.last_discovery)
                        : "—"}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        {/* Pagination */}
        {!isLoading && sortedNetworks.length > 0 && totalPages > 1 && (
          <PaginationBar
            page={page}
            totalPages={totalPages}
            onPrev={() => setPage((p) => Math.max(1, p - 1))}
            onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
          />
        )}
      </div>

      {/* ── Schedules section ─────────────────────────────────────────── */}
      <SchedulesSection />

      {/* ── Discovery section ─────────────────────────────────────────── */}
      <DiscoverySection />

      {/* ── DNS zones section ─────────────────────────────────────────── */}
      <DNSZonesSection />

      {/* Network detail panel */}
      {selectedNetwork && (
        <NetworkDetailPanel
          // The detail query includes inactive networks even when the table
          // filters them out.
          network={
            networkDetails ?? data?.data?.find((row) => row.id === selectedNetwork.id) ??
            selectedNetwork
          }
          onClose={() => setSelectedNetwork(null)}
        />
      )}

      {/* Add network modal */}
      {showAddNetwork && (
        <AddNetworkModal onClose={() => setShowAddNetwork(false)} />
      )}
    </div>
  );
}
