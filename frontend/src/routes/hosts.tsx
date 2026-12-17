import { useState, useEffect, useCallback, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import {
  Search,
  ScanLine,
  X,
  Trash2,
  Play,
  SlidersHorizontal,
  Plus,
  RefreshCw,
} from "lucide-react";
import {
  DataTable,
  SortTh,
  TableCard,
  TableHead,
  TableMessage,
  Td,
  Th,
} from "../components/data-table";
import { controlStyles, tableStyles } from "../lib/table-styles";
import type { SortOrder } from "../components/sort-header";
import { Button } from "../components/button";
import {
  useHosts,
  useUpdateHost,
  useBulkDeleteHosts,
  type BulkHostScope,
  type HostListFilters,
  type HostSortColumn,
} from "../api/hooks/use-hosts";
import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useToast } from "../components/toast-provider";
import {
  StatusBadge,
  PaginationBar,
  RunScanModal,
} from "../components";
import { describeGroupAdd, formatRelativeTime } from "../lib/utils";
import { cn } from "../lib/utils";
import { ColumnToggle } from "../components/column-toggle";
import type { ColumnDef } from "../components/column-toggle";
import { ExportButton } from "../components/export-button";
import { useTableKeyNav } from "../hooks/use-table-key-nav";
import { FilterBuilder } from "../components/filter-builder";
import type { FilterGroup } from "../lib/filter-expr";
import { deserializeFilter, serializeFilter } from "../lib/filter-expr";
import { useTags } from "../api/hooks/use-tags";
import { useGroups, useAddHostsToGroup } from "../api/hooks/use-groups";
import { InlineEditText } from "../components/inline-edit-text";
import { DeviceTypeBadge } from "../components/device-type-badge";
import {
  DEVICE_TYPES,
  DEVICE_TYPE_META,
  isDeviceType,
  type DeviceType,
} from "../lib/device-types";
import { ConfidenceCell, SkeletonRows } from "./hosts/list-parts";
import {
  BulkDeviceTypeDialog,
  BulkOSDialog,
  ReclassifyAllDialog,
} from "./hosts/bulk-classify";
import {
  CLASSIFICATION_FILTERS,
  isClassificationFilter,
  osFamilyOptions,
  type ClassificationFilter,
} from "./hosts/list-filters";
import type { HostResponse, HostWithDetails } from "./hosts/types";
import { HostDetailPanel } from "./hosts/host-detail-panel";
import { HostScanPanel } from "./hosts/host-scan-panel";

const PAGE_SIZE = 25;

/** The most hosts one bulk request may change (the API's cap). */
const MAX_BULK_HOSTS = 500;

type HostStatus = "all" | "up" | "down" | "unknown" | "gone";

const HOST_COLUMNS: ColumnDef[] = [
  { key: "ip", label: "IP Address", alwaysVisible: true },
  { key: "hostname", label: "Hostname" },
  { key: "status", label: "Status", alwaysVisible: true },
  { key: "device_type", label: "Type" },
  { key: "confidence", label: "Confidence" },
  { key: "os", label: "OS" },
  { key: "mac", label: "MAC Address" },
  { key: "vendor", label: "Vendor" },
  { key: "ports", label: "Open Ports" },
  { key: "tags", label: "Tags" },
  { key: "last_seen", label: "Last Seen" },
  { key: "scans", label: "Scans" },
];

function filterGroupFromParam(encoded: string | undefined): FilterGroup | null {
  if (!encoded) return null;
  const expr = deserializeFilter(encoded);
  return expr && "op" in expr && "conditions" in expr ? (expr as FilterGroup) : null;
}

export function HostsPage() {
  const [page, setPage] = useState(1);
  const [statusFilter, setStatusFilter] = useState<HostStatus>("all");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [sortBy, setSortBy] = useState<HostSortColumn>("last_seen");
  const [sortOrder, setSortOrder] = useState<SortOrder>("desc");
  const [osFilter, setOsFilter] = useState("");
  const [deviceTypeFilter, setDeviceTypeFilter] = useState<DeviceType | "">("");
  const [vendorFilter, setVendorFilter] = useState("");
  const [classificationFilter, setClassificationFilter] = useState<ClassificationFilter>("");
  const [scanIP, setScanIP] = useState<string | null>(null);
  // A scan started from the host details panel, shown beside it until the
  // user closes it or opens another host.
  const [hostScan, setHostScan] = useState<{
    hostId: string;
    scanId: string;
  } | null>(null);
  const [rowHost, setRowHost] = useState<HostResponse | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [bulkScanIPs, setBulkScanIPs] = useState<string[] | null>(null);
  const [bulkGroupOpen, setBulkGroupOpen] = useState(false);
  const [bulkDialog, setBulkDialog] = useState<"device_type" | "os" | "reclassify" | null>(null);
  // The list filters (as a JSON key) for which the user chose "all matching
  // hosts" instead of the selected page; any filter change drops it.
  const [allMatchingKey, setAllMatchingKey] = useState<string | null>(null);
  // Clearing or replacing the selection also drops "all matching hosts",
  // so selecting the page again never widens the scope by itself.
  const clearSelection = useCallback(() => {
    setSelectedIds(new Set());
    setAllMatchingKey(null);
  }, []);
  const [colVis, setColVis] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(HOST_COLUMNS.map((c) => [c.key, true])),
  );
  const search = useSearch({ from: "/hosts" });
  // Initialise the active filter from the URL ?filter= param on first render.
  const [activeFilter, setActiveFilter] = useState<FilterGroup | null>(() =>
    filterGroupFromParam(search.filter),
  );
  const [showFilterBuilder, setShowFilterBuilder] = useState(activeFilter !== null);
  const { mutateAsync: bulkDeleteHosts, isPending: isBulkDeleting } =
    useBulkDeleteHosts();
  const { mutateAsync: bulkAddToGroup, isPending: isBulkAddingToGroup } =
    useAddHostsToGroup();
  const { data: statsSummary } = useStatsSummary();
  const osFamilies = useMemo(
    () => osFamilyOptions(statsSummary?.hosts_by_os_family, osFilter),
    [statsSummary, osFilter],
  );
  const { data: allTags = [] } = useTags();
  const { data: allGroups = [] } = useGroups();
  const { mutateAsync: updateHostInline } = useUpdateHost();
  const { toast } = useToast();
  const navigate = useNavigate();

  // Certificate links can target hosts outside the current inventory page.
  const selectedHost: HostResponse | null = search.hostId ? { id: search.hostId } : rowHost;
  // Drop the docked scan once its host is no longer the open one (closed or
  // replaced), so reopening the host later doesn't bring it back.
  if (hostScan && hostScan.hostId !== selectedHost?.id) {
    setHostScan(null);
  }
  function closeHost() {
    setRowHost(null);
    if (search.hostId) {
      void navigate({ to: "/hosts", search: { filter: search.filter }, replace: true });
    }
  }

  // Debounce search input ~300ms
  // Use the functional updater form to compare against the previous debounced
  // value — this prevents the timer from clearing selection on mount (when both
  // searchInput and debouncedSearch are still "").
  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedSearch((prev) => {
        if (prev !== searchInput) {
          clearSelection();
        }
        return searchInput;
      });
      setPage(1);
    }, 300);
    return () => clearTimeout(timer);
  }, [searchInput, clearSelection]);

  // Reset page when filter changes
  const handleStatusChange = useCallback((value: HostStatus) => {
    setStatusFilter(value);
    setPage(1);
    clearSelection();
  }, [clearSelection]);

  const handleSort = useCallback(
    (column: HostSortColumn) => {
      if (sortBy === column) {
        setSortOrder((o) => (o === "asc" ? "desc" : "asc"));
      } else {
        setSortBy(column);
        setSortOrder("desc");
      }
      setPage(1);
    },
    [sortBy],
  );

  const toggleSelect = useCallback((id: string, checked: boolean) => {
    setAllMatchingKey(null);
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (checked) next.add(id);
      else next.delete(id);
      return next;
    });
  }, []);

  const toggleCol = useCallback((key: string) => {
    const col = HOST_COLUMNS.find((c) => c.key === key);
    if (col?.alwaysVisible) return;
    setColVis((prev) => ({ ...prev, [key]: !prev[key] }));
  }, []);

  // The list filters, without paging and sorting: what the bulk actions and
  // Reclassify apply to when they act on every matching host.
  const filterParams: HostListFilters = {
    ...(statusFilter !== "all" ? { status: statusFilter } : {}),
    ...(debouncedSearch ? { search: debouncedSearch } : {}),
    ...(osFilter ? { os: osFilter } : {}),
    ...(deviceTypeFilter ? { device_type: deviceTypeFilter } : {}),
    ...(vendorFilter ? { vendor: vendorFilter } : {}),
    ...CLASSIFICATION_FILTERS[classificationFilter].params,
    // Advanced filter — send the raw JSON expression to the backend
    ...(activeFilter ? { filter: JSON.stringify(activeFilter) } : {}),
  };
  const filterKey = JSON.stringify(filterParams);
  const queryParams = {
    page,
    page_size: PAGE_SIZE,
    sort_by: sortBy,
    sort_order: sortOrder,
    ...filterParams,
  };

  const handleApplyFilter = useCallback(
    (filter: FilterGroup | null) => {
      setActiveFilter(filter);
      setPage(1);
      clearSelection();
      // Persist to URL so the filter is shareable
      void navigate({
        to: "/hosts",
        search: { filter: serializeFilter(filter) },
        replace: true,
      });
    },
    [navigate, clearSelection],
  );

  const { data, isLoading, isError } = useHosts(queryParams);

  const hosts = useMemo(() => data?.data ?? [], [data]);
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 0;

  const { containerProps, isFocused, setFocusedIndex } = useTableKeyNav({
    items: hosts,
    onActivate: (host) => setRowHost(host),
    onSelect: (host) => {
      const id = host.id ?? "";
      toggleSelect(id, !selectedIds.has(id));
    },
    onEscape: closeHost,
  });

  const visibleColCount =
    HOST_COLUMNS.filter((c) => colVis[c.key] !== false).length + 2;

  // Reset keyboard focus when page/filters change
  useEffect(() => {
    setFocusedIndex(-1);
  }, [
    page,
    statusFilter,
    debouncedSearch,
    sortBy,
    sortOrder,
    osFilter,
    deviceTypeFilter,
    vendorFilter,
    classificationFilter,
    setFocusedIndex,
  ]);

  // Clamp page back when a filter/search change reduces total_pages below current page.
  // Must be in useEffect — calling setPage during render causes an infinite loop.
  useEffect(() => {
    if (!isLoading && totalPages > 0 && page > totalPages) {
      // Reacts to server-reported total_pages shrinking (e.g. after deletes);
      // a render-time setPage loops while the query result is unchanged.
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setPage(totalPages);
    }
  }, [isLoading, page, totalPages, setPage]);

  const totalMatching = pagination?.total_items ?? hosts.length;
  const pageSelected = hosts.length > 0 && selectedIds.size === hosts.length;
  // Bulk classification acts on every matching host only while the whole
  // page is still selected under the filters it was chosen for.
  const allMatching = allMatchingKey === filterKey && pageSelected;
  const bulkScope: BulkHostScope = allMatching
    ? { filters: filterParams }
    : { hostIds: Array.from(selectedIds) };
  const bulkCount = allMatching ? totalMatching : selectedIds.size;

  const toggleSelectAll = useCallback(() => {
    if (selectedIds.size === hosts.length && hosts.length > 0) {
      clearSelection();
    } else {
      setAllMatchingKey(null);
      setSelectedIds(new Set(hosts.map((h) => h.id ?? "")));
    }
  }, [selectedIds, hosts, clearSelection]);

  function handleScanSelected() {
    const ips = hosts
      .filter((h) => selectedIds.has(h.id ?? ""))
      .map((h) => h.ip_address ?? "")
      .filter(Boolean);
    if (ips.length === 0) return;
    setBulkScanIPs(ips);
  }

  async function handleBulkDelete() {
    const ids = Array.from(selectedIds);
    try {
      const result = await bulkDeleteHosts(ids);
      clearSelection();
      toast.success(
        `Deleted ${result?.deleted ?? ids.length} host${(result?.deleted ?? ids.length) !== 1 ? "s" : ""}`,
      );
      // Close the detail panel if the selected host was deleted
      if (selectedHost && selectedIds.has(selectedHost.id ?? "")) {
        setRowHost(null);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Bulk delete failed.");
    }
  }

  async function handleBulkAddToGroup(groupId: string) {
    setBulkGroupOpen(false);
    const ids = Array.from(selectedIds);
    try {
      const result = await bulkAddToGroup({ groupId, hostIds: ids });
      toast.success(describeGroupAdd(result?.added ?? 0));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to add hosts to group.");
    }
  }

  return (
    <>
      <div className="space-y-3">
        {/* Filter bar */}
        <div className={controlStyles.bar}>
          {/* Search input */}
          <div className="relative flex-1 min-w-40 max-w-sm">
            <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
            <input
              type="text"
              placeholder="Search by IP or hostname…"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              className={cn(controlStyles.field, "w-full pl-8")}
              aria-label="Search hosts"
            />
          </div>

          {/* Status select */}
          <select
            value={statusFilter}
            onChange={(e) => handleStatusChange(e.target.value as HostStatus)}
            className={controlStyles.field}
            aria-label="Filter by status"
          >
            <option value="all">All statuses</option>
            <option value="up">Up</option>
            <option value="down">Down</option>
            <option value="unknown">Unknown</option>
            <option value="gone">Gone</option>
          </select>

          {/* OS family select */}
          <select
            value={osFilter}
            onChange={(e) => {
              setOsFilter(e.target.value);
              setPage(1);
            }}
            className={controlStyles.field}
            aria-label="Filter by OS"
          >
            <option value="">All OS</option>
            {osFamilies.map((os) => (
              <option key={os} value={os}>
                {os}
              </option>
            ))}
          </select>

          {/* Device type select */}
          <select
            value={deviceTypeFilter}
            onChange={(e) => {
              const v = e.target.value;
              setDeviceTypeFilter(isDeviceType(v) ? v : "");
              setPage(1);
            }}
            className={controlStyles.field}
            aria-label="Filter by device type"
          >
            <option value="">All types</option>
            {DEVICE_TYPES.map((t) => (
              <option key={t} value={t}>
                {DEVICE_TYPE_META[t].label}
              </option>
            ))}
          </select>

          {/* Classification select */}
          <select
            value={classificationFilter}
            onChange={(e) => {
              const v = e.target.value;
              setClassificationFilter(isClassificationFilter(v) ? v : "");
              setPage(1);
            }}
            className={controlStyles.field}
            aria-label="Filter by classification"
          >
            {Object.entries(CLASSIFICATION_FILTERS).map(([value, f]) => (
              <option key={value} value={value}>
                {f.label}
              </option>
            ))}
          </select>

          {/* Vendor filter */}
          <input
            type="text"
            placeholder="Filter by vendor…"
            value={vendorFilter}
            onChange={(e) => {
              setVendorFilter(e.target.value);
              setPage(1);
            }}
            className={cn(controlStyles.field, "min-w-36")}
            aria-label="Filter by vendor"
          />

          <div className="flex items-center gap-2 sm:ml-auto">
            {/* Advanced filter toggle */}
            <button
              type="button"
              aria-label="Advanced filter"
              aria-pressed={showFilterBuilder}
              onClick={() => setShowFilterBuilder((s) => !s)}
              className={cn(
                "flex items-center gap-1 h-7 px-2 rounded border text-xs transition-colors",
                showFilterBuilder || activeFilter
                  ? "border-accent text-accent bg-accent/10"
                  : "border-border text-text-muted hover:text-text-primary hover:bg-surface-raised",
              )}
            >
              <SlidersHorizontal className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">Filter</span>
              {activeFilter && (
                <span className="ml-0.5 flex h-4 w-4 items-center justify-center rounded-full bg-accent text-white text-[10px] font-bold leading-none">
                  {activeFilter.conditions.length}
                </span>
              )}
            </button>

            <Button
              onClick={() => setScanIP("")}
              icon={<ScanLine className="h-3.5 w-3.5" />}
            >
              New scan
            </Button>
            <Button
              variant="secondary"
              onClick={() => setBulkDialog("reclassify")}
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              title="Re-run the device type classifier for the hosts matching the filter"
            >
              Reclassify
            </Button>
            <ExportButton
              basePath="/api/v1/hosts/export"
              params={{
                sort_by: sortBy,
                sort_order: sortOrder,
                ...(statusFilter !== "all" ? { status: statusFilter } : {}),
                ...(debouncedSearch ? { search: debouncedSearch } : {}),
                ...(osFilter ? { os: osFilter } : {}),
                ...(deviceTypeFilter ? { device_type: deviceTypeFilter } : {}),
                ...(vendorFilter ? { vendor: vendorFilter } : {}),
                ...CLASSIFICATION_FILTERS[classificationFilter].params,
                ...(activeFilter
                  ? { filter: JSON.stringify(activeFilter) }
                  : {}),
              }}
            />
            <ColumnToggle
              columns={HOST_COLUMNS}
              visibility={colVis}
              onToggle={toggleCol}
            />
          </div>
        </div>

        {/* Active filter chip */}
        {activeFilter && !showFilterBuilder && (
          <div className="flex items-center gap-2 flex-wrap">
            <span className="text-xs text-text-muted">Active filter:</span>
            <div className="flex items-center gap-1 px-2 py-0.5 rounded-full bg-accent/15 border border-accent/30 text-xs text-accent">
              <span>
                {activeFilter.op} — {activeFilter.conditions.length} condition
                {activeFilter.conditions.length !== 1 ? "s" : ""}
              </span>
              <button
                type="button"
                aria-label="Clear filter"
                onClick={() => handleApplyFilter(null)}
                className="ml-1 hover:text-accent/60 transition-colors"
              >
                <X className="h-3 w-3" />
              </button>
            </div>
          </div>
        )}

        {/* Filter builder panel */}
        {showFilterBuilder && (
          <FilterBuilder
            value={activeFilter}
            onApply={handleApplyFilter}
            tagSuggestions={allTags}
            groupOptions={allGroups.map((g) => ({ id: g.id, name: g.name }))}
          />
        )}

        {/* Bulk action bar */}
        {selectedIds.size > 0 && (
          <div className="flex items-center gap-3 px-4 py-2 rounded-lg border border-border bg-surface-raised text-xs flex-wrap">
            <span className="text-text-secondary font-medium">
              {allMatching
                ? `All ${totalMatching} matching hosts selected`
                : `${selectedIds.size} selected`}
            </span>
            {pageSelected && totalMatching > hosts.length &&
              (totalMatching <= MAX_BULK_HOSTS ? (
                <button
                  type="button"
                  onClick={() => setAllMatchingKey(allMatching ? null : filterKey)}
                  className="text-accent hover:underline"
                >
                  {allMatching
                    ? `Select only this page (${hosts.length})`
                    : `Select all ${totalMatching} matching hosts`}
                </button>
              ) : (
                <span className="text-text-muted">
                  {totalMatching} hosts match; narrow the filter to {MAX_BULK_HOSTS} or fewer to change them
                  all at once.
                </span>
              ))}
            <Button
              onClick={() => setBulkDialog("device_type")}
              className="text-xs h-7 px-2"
            >
              Set device type…
            </Button>
            <Button onClick={() => setBulkDialog("os")} className="text-xs h-7 px-2">
              Set OS…
            </Button>
            {!allMatching && (
              <Button
                icon={<Play className="h-3.5 w-3.5" />}
                onClick={handleScanSelected}
                className="text-xs h-7 px-2"
              >
                Scan selected
              </Button>
            )}
            {!allMatching && allGroups.length > 0 && (
              <div className="relative">
                <Button
                  icon={<Plus className="h-3.5 w-3.5" />}
                  onClick={() => setBulkGroupOpen((o) => !o)}
                  loading={isBulkAddingToGroup}
                  className="text-xs h-7 px-2"
                >
                  Add to group
                </Button>
                {bulkGroupOpen && (
                  <div className="absolute left-0 top-full mt-1 z-30 w-44 bg-surface border border-border rounded-md shadow-lg py-1 max-h-48 overflow-y-auto">
                    {allGroups.map((g) => (
                      <button
                        key={g.id}
                        type="button"
                        onClick={() => void handleBulkAddToGroup(g.id)}
                        className="w-full text-left px-3 py-1.5 text-xs hover:bg-surface-raised flex items-center gap-2"
                      >
                        <span
                          className="h-2 w-2 rounded-full shrink-0"
                          style={{ backgroundColor: g.color ?? "#64748b" }}
                        />
                        <span className="truncate">{g.name}</span>
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
            {!allMatching && (
              <Button
                variant="danger"
                icon={<Trash2 className="h-3.5 w-3.5" />}
                loading={isBulkDeleting}
                onClick={() => void handleBulkDelete()}
                className="text-xs h-7 px-2"
              >
                Delete selected
              </Button>
            )}
            <button
              type="button"
              onClick={clearSelection}
              className="text-text-muted hover:text-text-primary transition-colors"
            >
              Clear
            </button>
          </div>
        )}

        {/* Table card */}
        <TableCard
          footer={
            !isLoading &&
            hosts.length > 0 && (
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
          {/* Keyboard-navigable container */}
          <div
            {...containerProps}
            role="region"
            className={tableStyles.region}
            aria-label="Hosts table"
          >
            <DataTable>
              <TableHead>
                <Th className={tableStyles.checkCell}>
                  <input
                    type="checkbox"
                    aria-label="Select all hosts on this page"
                    checked={
                      hosts.length > 0 && selectedIds.size === hosts.length
                    }
                    ref={(el) => {
                      if (el)
                        el.indeterminate =
                          selectedIds.size > 0 &&
                          selectedIds.size < hosts.length;
                    }}
                    onChange={toggleSelectAll}
                    className="rounded border-border cursor-pointer accent-accent"
                  />
                </Th>
                <SortTh
                  label="IP Address"
                  column="ip_address"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                />
                {colVis.hostname && (
                  <SortTh
                    label="Hostname"
                    column="hostname"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                <SortTh
                  label="Status"
                  column="status"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                />
                {colVis.device_type && (
                  <SortTh
                    label="Type"
                    column="device_type"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.confidence && (
                  <SortTh
                    label="Confidence"
                    column="device_type_confidence"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.os && (
                  <SortTh
                    label="OS"
                    column="os_family"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.mac && (
                  <Th>MAC Address</Th>
                )}
                {colVis.vendor && (
                  <SortTh
                    label="Vendor"
                    column="vendor"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.ports && (
                  <SortTh
                    label="Open Ports"
                    column="open_ports"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.tags && (
                  <Th>Tags</Th>
                )}
                {colVis.last_seen && (
                  <SortTh
                    label="Last Seen"
                    column="last_seen"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.scans && (
                  <SortTh
                    label="Scans"
                    column="scan_count"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                <Th>
                  <span className="sr-only">Actions</span>
                </Th>
              </TableHead>
                <tbody>
                  {isError ? (
                    <TableMessage colSpan={visibleColCount} tone="danger">
                      Failed to load hosts.
                    </TableMessage>
                  ) : isLoading ? (
                    <SkeletonRows count={8} colVis={colVis} />
                  ) : hosts.length === 0 ? (
                    <TableMessage colSpan={visibleColCount}>
                      No hosts found.
                    </TableMessage>
                  ) : (
                    hosts.map((host, idx) => (
                      <tr
                        key={host.id}
                        onClick={() => {
                          setRowHost(host);
                          setFocusedIndex(idx);
                        }}
                        className={cn(
                          tableStyles.row,
                          tableStyles.rowInteractive,
                          isFocused(idx) && tableStyles.rowFocused,
                        )}
                      >
                        <Td
                          className={tableStyles.checkCell}
                          onClick={(e) => e.stopPropagation()}
                        >
                          <input
                            type="checkbox"
                            aria-label={`Select ${host.ip_address ?? "host"}`}
                            checked={selectedIds.has(host.id ?? "")}
                            onChange={(e) =>
                              toggleSelect(host.id ?? "", e.target.checked)
                            }
                            className="rounded border-border cursor-pointer accent-accent"
                          />
                        </Td>
                        <Td className="font-mono text-text-primary whitespace-nowrap">
                          {host.ip_address ?? "—"}
                        </Td>
                        {colVis.hostname && (
                          <Td
                            onClick={(e) => e.stopPropagation()}
                          >
                            <InlineEditText
                              value={host.hostname ?? ""}
                              placeholder={
                                (host as HostWithDetails).display_name ?? "—"
                              }
                              onSave={async (val) => {
                                await updateHostInline({
                                  hostId: host.id ?? "",
                                  body: { hostname: val },
                                });
                                toast.success("Hostname updated.");
                              }}
                            />
                          </Td>
                        )}
                        <Td>
                          <StatusBadge status={host.status ?? "unknown"} />
                        </Td>
                        {colVis.device_type && (
                          <Td>
                            <DeviceTypeBadge
                              type={host.device_type}
                              source={host.device_type_source}
                              confidence={host.device_type_confidence}
                            />
                          </Td>
                        )}
                        {colVis.confidence && (
                          <Td>
                            <ConfidenceCell host={host} />
                          </Td>
                        )}
                        {colVis.os && (
                          <Td className="text-text-secondary whitespace-nowrap">
                            {host.os_family ? (
                              <span title={host.os_name ?? undefined}>
                                {host.os_family}
                                {host.os_source === "manual" && (
                                  <span
                                    className="text-[10px] text-text-muted"
                                    aria-label="set manually"
                                  >
                                    {" "}·&nbsp;manual
                                  </span>
                                )}
                              </span>
                            ) : (
                              <span className="text-text-muted">—</span>
                            )}
                          </Td>
                        )}
                        {colVis.mac && (
                          <Td className="font-mono text-text-muted whitespace-nowrap">
                            {host.mac_address ?? "—"}
                          </Td>
                        )}
                        {colVis.vendor && (
                          <Td className="text-text-muted whitespace-nowrap">
                            {(host as HostWithDetails).vendor ?? "—"}
                          </Td>
                        )}
                        {colVis.ports && (
                          <Td className="tabular-nums text-text-secondary">
                            {(() => {
                              const count = (host as HostWithDetails)
                                .open_ports;
                              const observed = (host as HostWithDetails)
                                .observed_ports;
                              return (count != null && count > 0) ||
                                (count === 0 && (observed ?? 0) > 0) ? (
                                count
                              ) : (
                                <span className="text-text-muted">—</span>
                              );
                            })()}
                          </Td>
                        )}
                        {colVis.tags && (
                          <Td
                            onClick={(e) => e.stopPropagation()}
                          >
                            <div className="flex flex-wrap gap-1">
                              {((host as HostWithDetails).tags ?? []).length === 0 ? (
                                <span className="text-text-muted">—</span>
                              ) : (
                                ((host as HostWithDetails).tags ?? []).map((tag) => (
                                  <button
                                    key={tag}
                                    type="button"
                                    onClick={() =>
                                      handleApplyFilter({
                                        op: "AND",
                                        conditions: [
                                          {
                                            field: "tags",
                                            cmp: "contains",
                                            value: tag,
                                          },
                                        ],
                                      })
                                    }
                                    className="inline-flex items-center px-1.5 py-0.5 rounded-full text-[11px] font-medium bg-accent/15 text-accent border border-accent/20 hover:bg-accent/25 transition-colors cursor-pointer"
                                  >
                                    {tag}
                                  </button>
                                ))
                              )}
                            </div>
                          </Td>
                        )}
                        {colVis.last_seen && (
                          <Td className="text-text-muted whitespace-nowrap">
                            {host.last_seen
                              ? formatRelativeTime(host.last_seen)
                              : "—"}
                          </Td>
                        )}
                        {colVis.scans && (
                          <Td className="text-text-secondary tabular-nums">
                            {host.scan_count ?? "—"}
                          </Td>
                        )}
                        <Td>
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              setScanIP(host.ip_address ?? "");
                            }}
                            aria-label={`Scan ${host.ip_address ?? "host"}`}
                            className={cn(
                              "flex items-center gap-1 px-2 py-1 rounded text-xs",
                              "text-text-muted border border-border",
                              "hover:text-accent hover:border-accent hover:bg-accent/5",
                              "transition-colors",
                            )}
                          >
                            <ScanLine className="h-3 w-3" />
                            Scan
                          </button>
                        </Td>
                      </tr>
                    ))
                  )}
                </tbody>
            </DataTable>
          </div>
        </TableCard>
      </div>

      {bulkDialog === "device_type" && (
        <BulkDeviceTypeDialog
          scope={bulkScope}
          count={bulkCount}
          onClose={() => setBulkDialog(null)}
          onDone={() => {
            setBulkDialog(null);
            clearSelection();
          }}
        />
      )}
      {bulkDialog === "os" && (
        <BulkOSDialog
          scope={bulkScope}
          count={bulkCount}
          onClose={() => setBulkDialog(null)}
          onDone={() => {
            setBulkDialog(null);
            clearSelection();
          }}
        />
      )}
      {bulkDialog === "reclassify" && (
        <ReclassifyAllDialog
          filters={filterParams}
          count={totalMatching}
          onClose={() => setBulkDialog(null)}
        />
      )}

      {bulkScanIPs !== null && (
        <RunScanModal
          initialTargets={bulkScanIPs}
          onClose={() => setBulkScanIPs(null)}
          onSubmitted={() => {
            setBulkScanIPs(null);
            clearSelection();
            void navigate({ to: "/scans" });
          }}
        />
      )}

      {selectedHost && (
        <HostDetailPanel
          key={selectedHost.id}
          host={selectedHost}
          certPort={search.hostId ? search.certPort : undefined}
          onClose={closeHost}
          onScan={(ip) => setScanIP(ip)}
          onScanStarted={(scanId) =>
            setHostScan({ hostId: selectedHost.id ?? "", scanId })
          }
          allTags={allTags}
          onTagFilter={(tag) => {
            handleApplyFilter({
              op: "AND",
              conditions: [{ field: "tags", cmp: "contains", value: tag }],
            });
            setShowFilterBuilder(true);
          }}
          allGroups={allGroups}
        />
      )}

      {selectedHost && hostScan && hostScan.hostId === selectedHost.id && (
        <HostScanPanel
          key={hostScan.scanId}
          scanId={hostScan.scanId}
          onClose={() => setHostScan(null)}
          onScanAgain={(targets) => setScanIP(targets.join(", "))}
        />
      )}

      {/* After the panels, so the dialog stacks above the host panel. */}
      {scanIP !== null && (
        <RunScanModal
          initialTarget={scanIP}
          onClose={() => setScanIP(null)}
          onSubmitted={(scanId, started) => {
            // Started with a host panel open: follow the scan beside it.
            // A scan that could not be started stays pending; don't dock it.
            if (scanId && started && selectedHost?.id) {
              setHostScan({ hostId: selectedHost.id, scanId });
            }
          }}
        />
      )}
    </>
  );
}
