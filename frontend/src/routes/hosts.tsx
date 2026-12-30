import { hostOwner, selectedOwners } from "../components/scan-how";
import { formatPortTime } from "../lib/scan-time";
import { formatDuration } from "../lib/utils";
import { HostSpeed } from "./hosts/host-speed";
import { useState, useEffect, useCallback, useMemo } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import {
  ScanLine,
  SlidersHorizontal,
  RefreshCw,
  ListChecks,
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
  useBulkDeleteHosts,
  type BulkHostScope,
  type HostListFilters,
  type HostSortColumn,
} from "../api/hooks/use-hosts";
import { useCatalog } from "../api/hooks/use-catalog";
import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useToast } from "../components/toast-provider";
import {
  StatusBadge,
  PaginationBar,
  RunScanModal,
} from "../components";
import { useUrlText } from "../lib/url-state";
import { countSummary, describeGroupAdd, formatRelativeTime } from "../lib/utils";
import { cn } from "../lib/utils";
import { ColumnToggle } from "../components/column-toggle";
import { ExportButton } from "../components/export-button";
import { DEFAULT_PAGE_SIZE } from "../lib/pagination";
import { useTableKeyNav } from "../hooks/use-table-key-nav";
import { FilterBuilder } from "../components/filter-builder";
import type { FilterGroup } from "../lib/filter-expr";
import { serializeFilter } from "../lib/filter-expr";
import { useActiveFilter } from "./hosts/use-active-filter";
import { useTags } from "../api/hooks/use-tags";
import { useAddHostsToGroup } from "../api/hooks/use-groups";
import { HostType } from "./hosts/host-type";
import { isDeviceType, type DeviceType } from "../lib/device-types";
import { ConfidenceCell, HostTags, PortScanCell, SkeletonRows } from "./hosts/list-parts";
import {
  BulkDeleteDialog,
  BulkDeviceTypeDialog,
  BulkOSDialog,
  ReclassifyAllDialog,
} from "./hosts/bulk-classify";
import {
  CLASSIFICATION_FILTERS,
  osFamilyOptions,
  type ClassificationFilter,
} from "./hosts/list-filters";
import {
  DEFAULT_HOST_ORDER,
  DEFAULT_HOST_SORT,
  patchHostsSearch,
  type HostsSearch,
} from "./hosts/search";
import type { HostResponse, HostWithDetails } from "./hosts/types";
import { deviceAddresses, joinable } from "./hosts/identity";
import { AddressList } from "./hosts/device-addresses";
import { BulkActionBar } from "./hosts/bulk-bar";
import { FilterChip } from "./hosts/filter-chip";
import { FilterControls } from "./hosts/filter-controls";
import { HOST_COLUMNS, SORTED_COLUMNS } from "./hosts/columns";
import { CoverageMatrix } from "./hosts/coverage-matrix";
import { CoveragePanel } from "./hosts/coverage-panel";
import { BulkSmartScanDialog } from "./hosts/bulk-smart-scan";
import { gapStage } from "./hosts/coverage-filter";
import { HostDetailPanel, type HostListNav } from "./hosts/host-detail-panel";
import { HostScanPanel } from "./hosts/host-scan-panel";
import { HostnameCell } from "./hosts/hostname-cell";
import { authGeneration, useAuth } from "../lib/auth";
import { ProductsCell } from "./hosts/products-cell";
import { ToolbarToggle } from "./hosts/toolbar-toggle";
import { BulkTagsDialog } from "./hosts/bulk-tags";
import { useHostPermissions } from "./hosts/use-host-permissions";

function ProductFilter({ value, clear }: { value: string; clear: () => void }) {
  const { data } = useCatalog();
  const product = data?.products.find((p) => (p.host_filter ?? p.id) === value);
  return (
    <FilterChip label="Product" clearLabel="Clear product filter" onClear={clear}>
      {product?.name ?? (value.startsWith("~") ? "Local product" : value)}
    </FilterChip>
  );
}

export function HostsPage() {
  const { authRequired } = useAuth();
  if (authRequired) return null;
  return <HostsView key={authGeneration()} />;
}

function HostsView() {
  // The list's filters, sort, page and the open host live in the URL (see
  // hosts/search.ts), so a view can be bookmarked and Back/Forward restore it.
  const search = useSearch({ from: "/hosts" });
  const navigate = useNavigate({ from: "/hosts" });
  /**
   * Updates the URL. Discrete changes push a history entry (Back undoes
   * them); `replace` is for typed text and clamping.
   */
  const updateSearch = useCallback(
    (patch: Partial<HostsSearch>, opts?: { replace?: boolean }) =>
      navigate({
        to: "/hosts",
        search: (prev: HostsSearch) => patchHostsSearch(prev, patch),
        replace: opts?.replace ?? false,
        // Only a new page goes back to the top; a filter or sort change
        // leaves the view where it is.
        resetScroll: "page" in patch && !opts?.replace,
      }),
    [navigate],
  );
  const page = search.page ?? 1;
  const pageSize = search.size ?? DEFAULT_PAGE_SIZE;
  const statusFilter = search.status ?? "all";
  const debouncedSearch = search.q ?? "";
  const sortBy: HostSortColumn = search.sort ?? DEFAULT_HOST_SORT;
  const sortOrder: SortOrder = search.order ?? DEFAULT_HOST_ORDER;
  const osFilter = search.os ?? "";
  const deviceTypeFilter: DeviceType | "" = isDeviceType(search.type) ? search.type : "";
  const vendorFilter = search.vendor ?? "";
  const classificationFilter: ClassificationFilter = search.class ?? "";
  const { activeFilter, awaitingGroupId, allGroups } = useActiveFilter(search.filter);
  const commitSearchText = useCallback(
    (q: string) => void updateSearch({ q: q || undefined }, { replace: true }),
    [updateSearch],
  );
  const [searchInput, setSearchInput] = useUrlText(debouncedSearch, commitSearchText);
  const commitVendor = useCallback(
    (vendor: string) => void updateSearch({ vendor: vendor || undefined }, { replace: true }),
    [updateSearch],
  );
  const [vendorInput, setVendorInput] = useUrlText(vendorFilter, commitVendor);
  const [scanTarget, setScanTarget] = useState<{ text: string; owners?: Record<string, string> } | null>(null);
  // A scan started from the host details panel, shown beside it until the
  // user closes it or opens another host.
  const [hostScan, setHostScan] = useState<{ hostId: string; scanId: string; owners?: Record<string, string> } | null>(null);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [bulkScanHosts, setBulkScanHosts] = useState<Record<string, string> | null>(null);
  const [deleteRows, setDeleteRows] = useState<{ id: string; ip_address: string }[]>([]);
  const [bulkDialog, setBulkDialog] = useState<"device_type" | "os" | "smart_scan" | "reclassify" | "delete" | "tags" | null>(null);
  // The list filters (as a JSON key) for which the user chose "all matching
  // hosts" instead of the selected page; any filter change drops it.
  const [allMatchingKey, setAllMatchingKey] = useState<string | null>(null);
  // Clearing or replacing the selection also drops "all matching hosts",
  // so selecting the page again never widens the scope by itself. An open
  // delete or smart scan dialog closes too: it was about the old selection.
  const clearSelection = useCallback(() => {
    setSelectedIds(new Set());
    setAllMatchingKey(null);
    setBulkDialog((open) => (open === "delete" || open === "smart_scan" ? null : open));
  }, []);
  // Column choices live for this visit. A bookmarked sort reveals its
  // column until the user explicitly chooses to hide it.
  const [chosenColVis, setColVis] = useState<Record<string, boolean>>({});
  const sortedColumn = SORTED_COLUMNS[sortBy];
  const colVis = Object.fromEntries(HOST_COLUMNS.map((c) => [
    c.key, chosenColVis[c.key] ?? (c.key === sortedColumn || c.defaultVisible !== false),
  ]));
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
  const { toast } = useToast();
  const {
    canEditHosts, canBulkClassify, canBulkOS, canReclassify,
    canBulkDelete, canBulkTag, canAddToGroup, canScan, canSmartScan, canSelect,
  } = useHostPermissions();
  // The list filters, without paging and sorting: what the bulk actions and
  // Reclassify apply to when they act on every matching host.
  const filterParams: HostListFilters = {
    ...(statusFilter !== "all" ? { status: statusFilter } : {}),
    ...(search.conflicts ? { pending_mac: search.conflicts === "pending" } : {}),
    ...(search.scanning ? { ignore_scanning: search.scanning === "paused" } : {}),
    ...(debouncedSearch ? { search: debouncedSearch } : {}),
    ...(osFilter ? { os: osFilter } : {}),
    ...(search.product ? { product: search.product } : {}),
    ...(deviceTypeFilter ? { device_type: deviceTypeFilter } : {}),
    ...(vendorFilter ? { vendor: vendorFilter } : {}),
    ...CLASSIFICATION_FILTERS[classificationFilter].params,
    ...(search.net ? { network: search.net } : {}),
    // Advanced filter — send the raw JSON expression to the backend
    ...(activeFilter ? { filter: JSON.stringify(activeFilter) } : {}),
  };
  const filterKey = JSON.stringify(filterParams);
  const isFiltered = Object.keys(filterParams).length > 0;
  const selectionKey = JSON.stringify([filterKey, page, pageSize, sortBy, sortOrder]);
  const [selectedView, setSelectedView] = useState(selectionKey);
  if (selectedView !== selectionKey) {
    setSelectedView(selectionKey);
    clearSelection();
  }
  const matching = useHosts({ ...filterParams, selection: true, enabled: allMatchingKey === filterKey });
  const { data, isLoading: hostsLoading, isError } = useHosts({
    page,
    page_size: pageSize,
    sort_by: sortBy,
    sort_order: sortOrder,
    ...filterParams,
    enabled: !awaitingGroupId,
  });
  const isLoading = hostsLoading || awaitingGroupId;

  const hosts = useMemo(() => data?.data ?? [], [data]);
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 0;
  const totalMatching = pagination?.total_items ?? hosts.length;

  // The open host comes from ?hostId=. The list row, when the host is on
  // this page, shows its details at once; certificate links can also target
  // hosts outside the current page.
  const selectedHost: Partial<HostResponse> | null = search.hostId
    ? (hosts.find((h) => h.id === search.hostId) ?? { id: search.hostId })
    : null;
  // Drop the docked scan once its host is no longer the open one (closed or
  // replaced), so reopening the host later doesn't bring it back.
  if (hostScan && hostScan.hostId !== selectedHost?.id) {
    setHostScan(null);
  }
  // Opening a host pushes an entry, so Back closes the panel before it
  // leaves the page; closing pushes too, so Forward reopens it.
  const openHost = useCallback(
    (host: HostResponse) => {
      if (!host.id) return;
      void navigate({
        to: "/hosts",
        search: (prev: HostsSearch) => ({ ...prev, hostId: host.addresses?.find((a) => a.ip_address === debouncedSearch)?.id ?? host.id, certPort: undefined }),
        // The list stays where it is scrolled behind the panel.
        resetScroll: false,
      });
    },
    [navigate, debouncedSearch],
  );
  function closeHost() {
    setEdgeAfterLoad(null);
    if (search.hostId) {
      void navigate({
        to: "/hosts",
        search: (prev: HostsSearch) => ({ ...prev, hostId: undefined, certPort: undefined }),
        resetScroll: false,
      });
    }
  }

  // Previous/next host step through the list as it is filtered and sorted,
  // replacing the open entry so Back still leaves the panel in one step. At
  // the end of a page they continue on the neighboring page: the page
  // changes first, and the host at that edge opens once the page is loaded.
  const hostIndex = hosts.findIndex((h) => h.id === search.hostId);
  // Set while a step waits for the neighboring page; it applies only to the
  // filters it was started under, and only while a host is open.
  const [edgeAfterLoad, setEdgeAfterLoad] = useState<{
    targetPage: number;
    edge: "first" | "last";
    filterKey: string;
  } | null>(null);
  const showHost = useCallback(
    (hostId: string, patch: Partial<HostsSearch> = {}) =>
      navigate({
        to: "/hosts",
        search: (prev: HostsSearch) => ({ ...prev, ...patch, hostId, certPort: undefined }),
        replace: true,
        resetScroll: false,
      }),
    [navigate],
  );
  useEffect(() => {
    if (!edgeAfterLoad) return;
    if (!search.hostId || edgeAfterLoad.filterKey !== filterKey) {
      setEdgeAfterLoad(null);
      return;
    }
    if (page !== edgeAfterLoad.targetPage || pagination?.page !== page || hosts.length === 0) return;
    setEdgeAfterLoad(null);
    const target = edgeAfterLoad.edge === "first" ? hosts[0] : hosts[hosts.length - 1];
    if (target?.id) void showHost(target.id);
  }, [edgeAfterLoad, hosts, pagination?.page, page, showHost, search.hostId, filterKey]);
  function stepHost(step: -1 | 1) {
    const next = hosts[hostIndex + step];
    if (next?.id) {
      void showHost(next.id);
    } else {
      setEdgeAfterLoad({ targetPage: page + step, edge: step === 1 ? "first" : "last", filterKey });
      void updateSearch({ page: page + step }, { replace: true });
    }
  }
  const listNav: HostListNav | undefined =
    hostIndex < 0
      ? undefined
      : {
          position: `${(page - 1) * pageSize + hostIndex + 1} of ${totalMatching}`,
          onPrev: hostIndex > 0 || page > 1 ? () => stepHost(-1) : undefined,
          onNext: hostIndex < hosts.length - 1 || page < totalPages ? () => stepHost(1) : undefined,
        };

  const handleSort = useCallback(
    (column: HostSortColumn) => {
      if (sortBy === column) {
        void updateSearch({ sort: column, order: sortOrder === "asc" ? "desc" : "asc" });
      } else {
        void updateSearch({ sort: column, order: "desc" });
      }
    },
    [sortBy, sortOrder, updateSearch],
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

  function toggleCol(key: string) {
    const col = HOST_COLUMNS.find((c) => c.key === key);
    if (col?.alwaysVisible) return;
    setColVis((prev) => ({ ...prev, [key]: !colVis[key] }));
  }

  const handleApplyFilter = useCallback(
    (filter: FilterGroup | null) => void updateSearch({ filter: serializeFilter(filter) }),
    [updateSearch],
  );

  const showCoverage = search.view === "coverage";

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: hosts,
    onActivate: openHost,
    onSelect: (host) => {
      if (!canSelect) return;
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
    pageSize,
    statusFilter,
    search.scanning,
    search.conflicts,
    debouncedSearch,
    sortBy,
    sortOrder,
    osFilter,
    deviceTypeFilter,
    vendorFilter,
    classificationFilter,
    setFocusedIndex,
  ]);

  // Clamp the page back when the result shrinks below it (a URL with a page
  // past the end, or deletes), replacing the entry so Back skips it.
  useEffect(() => {
    if (!isLoading && totalPages > 0 && page > totalPages) {
      void updateSearch({ page: totalPages }, { replace: true });
    }
  }, [isLoading, page, totalPages, updateSearch]);

  // Every host, for "12 of 58 hosts" while a filter narrows the list.
  const unfilteredTotal = statsSummary?.hosts_by_status
    ? Object.values(statsSummary.hosts_by_status).reduce((a, b) => a + b, 0)
    : undefined;
  const selectedOnPage = hosts.filter((host) => selectedIds.has(host.id ?? "")).length;
  if (selectedOnPage < selectedIds.size) clearSelection();
  const pageSelected = hosts.length > 0 && selectedOnPage === hosts.length;
  // Bulk classification acts on every matching host only while the whole
  // page is still selected under the filters it was chosen for.
  const allMatching = allMatchingKey === filterKey && pageSelected;
  const complete = !allMatching || (matching.data?.data?.length === totalMatching && !matching.isFetching);
  const selectedRows = allMatching ? matching.data?.data ?? [] : hosts.filter((h) => selectedIds.has(h.id ?? ""));
  const addresses = deviceAddresses(selectedRows);
  const addressIds = addresses.map((a) => a.id);
  const bulkScope: BulkHostScope = allMatching ? { filters: filterParams } : { hostIds: addressIds };
  const bulkCount = complete ? addresses.length : totalMatching;
  const tooMany = addresses.length > 500;
  const resolving = allMatching && (matching.isFetching || matching.isError);
  const ready = complete && addresses.length > 0 && !tooMany;

  const toggleSelectAll = useCallback(() => {
    if (pageSelected) {
      clearSelection();
    } else {
      setAllMatchingKey(null);
      setSelectedIds(new Set(hosts.map((h) => h.id ?? "")));
    }
  }, [pageSelected, hosts, clearSelection]);

  const scannableHosts = deviceAddresses(selectedRows.filter((h) => !h.ip_vacated));
  function handleScanSelected() {
    setBulkScanHosts(Object.fromEntries(scannableHosts.map((h) => [h.ip_address!, h.id!])));
  }

  async function handleBulkDelete() {
    const ids = deleteRows.map((a) => a.id);
    try {
      const result = await bulkDeleteHosts(ids);
      clearSelection();
      toast.success(
        `Deleted ${result?.deleted ?? ids.length} host${(result?.deleted ?? ids.length) !== 1 ? "s" : ""}`,
      );
      // Close the detail panel if the selected host was deleted
      if (selectedHost && ids.includes(selectedHost.id ?? "")) {
        closeHost();
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Bulk delete failed.");
    }
  }

  async function handleBulkAddToGroup(groupId: string) {
    const ids = addressIds;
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
          <FilterControls
            search={searchInput}
            onSearch={setSearchInput}
            status={statusFilter}
            scanning={search.scanning}
            conflicts={search.conflicts}
            os={osFilter}
            osFamilies={osFamilies}
            deviceType={deviceTypeFilter}
            classification={classificationFilter}
            vendor={vendorInput}
            onVendor={setVendorInput}
            onChange={(patch) => void updateSearch(patch)}
          />

          {/* Wraps, or the buttons widen the whole bar past the page on phones.
              Aligned to the end: the Export and Columns menus open to the left
              and would be cut off at the start of a row. */}
          <div className="flex flex-wrap items-center justify-end gap-2 sm:ml-auto">
            {/* Advanced filter toggle */}
            <ToolbarToggle
              name="Advanced filter"
              label="Filter"
              icon={SlidersHorizontal}
              pressed={showFilterBuilder}
              active={showFilterBuilder || activeFilter !== null}
              onClick={() => setShowFilterBuilder((s) => !s)}
            >
              {activeFilter && (
                <span className="ml-0.5 flex h-4 w-4 items-center justify-center rounded-full bg-action text-on-action text-[10px] font-bold leading-none">
                  {activeFilter.conditions.length}
                </span>
              )}
            </ToolbarToggle>
            <ToolbarToggle
              name="Coverage"
              label="Coverage"
              icon={ListChecks}
              pressed={showCoverage}
              title="Show what is known and missing for each host"
              onClick={() => void updateSearch({ view: showCoverage ? undefined : "coverage" })}
            />

            {canScan && (
              <Button
                onClick={() => setScanTarget({ text: "" })}
                icon={<ScanLine className="h-3.5 w-3.5" />}
              >
                New scan
              </Button>
            )}
            {canReclassify && (
              <Button
                variant="secondary"
                onClick={() => setBulkDialog("reclassify")}
                icon={<RefreshCw className="h-3.5 w-3.5" />}
                title="Re-run the device type classifier for the hosts matching the filter"
              >
                Reclassify
              </Button>
            )}
            <ExportButton
              basePath="/api/v1/hosts/export"
              description="The OS column shows the family or a named platform."
              params={{ sort_by: sortBy, sort_order: sortOrder, ...filterParams }}
            />
            {!showCoverage && (
              <ColumnToggle columns={HOST_COLUMNS} visibility={colVis} onToggle={toggleCol} />
            )}
          </div>
        </div>

        {showCoverage && (
          <CoveragePanel
            filters={filterParams}
            activeFilter={activeFilter}
            enabled={!awaitingGroupId}
            onFilter={handleApplyFilter}
          />
        )}

        {search.product && (
          <ProductFilter value={search.product} clear={() => void updateSearch({ product: undefined })} />
        )}

        {/* Set by links from the address map */}
        {search.net && (
          <FilterChip
            label="Network:"
            clearLabel="Clear network filter"
            onClear={() => void updateSearch({ net: undefined })}
          >
            <span className="font-mono">{search.net}</span>
          </FilterChip>
        )}

        {activeFilter && !showFilterBuilder && (
          <FilterChip
            label="Active filter:"
            clearLabel="Clear filter"
            onClear={() => handleApplyFilter(null)}
          >
            {activeFilter.op} — {activeFilter.conditions.length} condition
            {activeFilter.conditions.length !== 1 ? "s" : ""}
          </FilterChip>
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
          <BulkActionBar
            selectedCount={selectedIds.size}
            addressCount={complete ? bulkCount : 0}
            onTags={canBulkTag && ready ? () => setBulkDialog("tags") : undefined}
            joinIds={canEditHosts && hosts.every((h) => !selectedIds.has(h.id ?? "") || joinable(h))
              ? [...selectedIds] : undefined}
            pageCount={hosts.length}
            pageSelected={pageSelected}
            totalMatching={totalMatching}
            allMatching={allMatching}
            groups={allGroups}
            deleting={isBulkDeleting}
            addingToGroup={isBulkAddingToGroup}
            onToggleAllMatching={() => setAllMatchingKey(allMatching ? null : filterKey)}
            onDeviceType={canBulkClassify && !resolving && !tooMany ? () => setBulkDialog("device_type") : undefined}
            onOS={canBulkOS && !resolving && !tooMany ? () => setBulkDialog("os") : undefined}
            onScan={canScan && ready && scannableHosts.length > 0 ? handleScanSelected : undefined}
            onAddToGroup={canAddToGroup && ready ? (groupId) => void handleBulkAddToGroup(groupId) : undefined}
            onSmartScan={canSmartScan && !resolving && !tooMany ? () => setBulkDialog("smart_scan") : undefined}
            onDelete={canBulkDelete && ready ? () => { setDeleteRows(addresses); setBulkDialog("delete"); } : undefined}
            onClear={clearSelection}
          />
        )}

        {tooMany && <p role="alert">Select at most 500 addresses for a bulk change.</p>}
        {allMatching && matching.isError && <p role="alert">Could not load matching addresses.</p>}
        {/* Table card */}
        <TableCard
          footer={
            !isLoading &&
            hosts.length > 0 && (
              <PaginationBar
                page={page}
                totalPages={totalPages}
                onPrev={() => void updateSearch({ page: Math.max(1, page - 1) })}
                onNext={() => void updateSearch({ page: Math.min(totalPages, page + 1) })}
                summary={countSummary(totalMatching, isFiltered ? unfilteredTotal : undefined, "host")}
                pageSize={pageSize}
                onPageSizeChange={(size) => void updateSearch({ size })}
                className="pt-2"
              />
            )
          }
        >
          {/* Keyboard-navigable container */}
          <div
            {...containerProps}
            className={tableStyles.region}
            aria-label="Hosts table"
          >
            {showCoverage ? (
              <CoverageMatrix
                hosts={hosts}
                isLoading={isLoading}
                isError={isError}
                filters={filterParams}
                activeFilter={activeFilter}
                enabled={!awaitingGroupId}
                onFilter={handleApplyFilter}
                sortBy={sortBy}
                sortOrder={sortOrder}
                onSort={handleSort}
                canSelect={canSelect}
                selectedIds={selectedIds}
                pageSelected={pageSelected}
                onToggleAll={toggleSelectAll}
                onToggle={toggleSelect}
                isFocused={isFocused}
                rowProps={rowProps}
                onOpen={(host, index) => {
                  openHost(host);
                  setFocusedIndex(index);
                }}
              />
            ) : (
            <DataTable className="whitespace-nowrap">
              <TableHead>
                <Th className={tableStyles.checkCell}>
                  {canSelect && <input
                    type="checkbox"
                    aria-label="Select all hosts on this page"
                    checked={pageSelected}
                    ref={(el) => {
                      if (el)
                        el.indeterminate =
                          selectedIds.size > 0 && !pageSelected;
                    }}
                    onChange={toggleSelectAll}
                    className="rounded border-border cursor-pointer accent-accent"
                  />}
                </Th>
                <SortTh
                  label="Address"
                  column="ip_address"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                />
                {colVis.hostname && (
                  <SortTh
                    label="Name"
                    column="display_name"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.status && (
                  <SortTh label="Status" column="status" sortBy={sortBy} sortOrder={sortOrder} onSort={handleSort} />
                )}
                {colVis.device_type && (
                  <SortTh
                    label="Type"
                    column="device_type"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.products && <Th>Device</Th>}
                {colVis.confidence && (
                  <SortTh
                    label="Confidence"
                    column="device_type_confidence"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.speed && (
                  <SortTh
                    label="Avg RTT"
                    column="response_time_avg_ms"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.portTime && (
                  <SortTh label="Time/port" column="scan_ms_per_port"
                    sortBy={sortBy} sortOrder={sortOrder} onSort={handleSort} />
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
                {colVis.software && <Th>Software</Th>}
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
                    label="Ports"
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
                    label="Last seen"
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
                {colVis.score && (
                  <SortTh label="Score" column="knowledge_score"
                    sortBy={sortBy} sortOrder={sortOrder} onSort={handleSort} />
                )}
                {colVis.portScan && (
                  <SortTh label="Port scanned" column="last_port_scan"
                    sortBy={sortBy} sortOrder={sortOrder} onSort={handleSort} />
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
                        {...rowProps(idx)}
                        onClick={() => {
                          openHost(host);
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
                          {canSelect && <input
                            type="checkbox"
                            aria-label={`Select ${host.ip_address ?? "host"}`}
                            checked={selectedIds.has(host.id ?? "")}
                            onChange={(e) =>
                              toggleSelect(host.id ?? "", e.target.checked)
                            }
                            className="rounded border-border cursor-pointer accent-accent"
                          />}
                        </Td>
                        <Td className="font-mono text-text-primary whitespace-nowrap">
                          <span className="flex max-w-44 items-center gap-2">
                            <span title={host.status ?? "unknown"} className={cn(
                              "size-2 shrink-0 rounded-full",
                              host.status === "up" ? "bg-success" : host.status === "down" ? "bg-danger" : "bg-text-muted",
                            )}>
                              <span className="sr-only">{host.status ?? "unknown"}</span>
                            </span>
                            <AddressList host={host} />
                          </span>
                        </Td>
                        {colVis.hostname && (
                          <Td
                            onClick={(e) => e.stopPropagation()}
                          >
                            <HostnameCell host={host} editable={canEditHosts} />
                          </Td>
                        )}
                        {colVis.status && <Td><StatusBadge status={host.status ?? "unknown"} /></Td>}
                        {colVis.device_type && (
                          <Td className={host.device_type && host.device_type !== "unknown" ? "text-text-secondary" : "text-text-muted"}>
                            <HostType type={host.device_type} />
                          </Td>
                        )}
                        {colVis.products && <ProductsCell host={host} kind="hardware" />}
                        {colVis.confidence && (
                          <Td>
                            <ConfidenceCell host={host} />
                          </Td>
                        )}
                        {colVis.speed && (
                          <Td>
                            <HostSpeed ms={host.response_time_avg_ms} />
                          </Td>
                        )}
                        {colVis.portTime && (
                          <Td className="whitespace-nowrap tabular-nums">
                            <span
                              title={
                                host.scan_duration_ms && host.scan_port_count
                                  ? `${formatDuration(host.scan_duration_ms)} across ${host.scan_port_count.toLocaleString()} ` +
                                    `${host.scan_port_count === 1 ? "port" : "ports"} · latest measured scan without service or OS detection`
                                  : "No time per port from a scan without service or OS detection"
                              }
                            >
                              {formatPortTime(host.scan_duration_ms, host.scan_port_count)}
                            </span>
                          </Td>
                        )}
                        {colVis.os && <ProductsCell host={host} kind="os" />}
                        {colVis.software && <ProductsCell host={host} kind="software" />}
                        {colVis.mac && (
                          <Td className="font-mono text-text-muted whitespace-nowrap">
                            {host.mac_address ?? "—"}
                          </Td>
                        )}
                        {colVis.vendor && (
                          <Td className="text-text-muted whitespace-nowrap">
                            <span className="block max-w-52 truncate" title={host.vendor}>{host.vendor ?? "—"}</span>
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
                          <HostTags host={host} onFilter={(tag) => handleApplyFilter({
                            op: "AND", conditions: [{ field: "tags", cmp: "contains", value: tag }],
                          })} />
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
                        {colVis.score && (
                          <Td className="text-text-secondary tabular-nums">{host.knowledge_score ?? "—"}</Td>
                        )}
                        {colVis.portScan && (
                          <Td className="text-text-muted whitespace-nowrap">
                            <PortScanCell host={host} />
                          </Td>
                        )}
                        <Td>
                          {canScan && <button
                            type="button"
                            disabled={Boolean(host.ip_vacated)}
                            title={host.ip_vacated ? "IP vacated — another host now holds this address" : undefined}
                            onClick={(e) => {
                              e.stopPropagation();
                              setScanTarget({ text: host.ip_address ?? "", owners: hostOwner(host.ip_address, host.id) });
                            }}
                            aria-label={`Scan ${host.ip_address ?? "host"}`}
                            className={cn(
                              "flex items-center gap-1 px-2 py-1 rounded text-xs",
                              "text-text-muted border border-border",
                              "hover:text-accent hover:border-accent hover:bg-accent/5",
                              "disabled:opacity-40 disabled:cursor-not-allowed disabled:hover:text-text-muted disabled:hover:border-border disabled:hover:bg-transparent",
                              "transition-colors",
                            )}
                          >
                            <ScanLine className="h-3 w-3" />
                            Scan
                          </button>}
                        </Td>
                      </tr>
                    ))
                  )}
                </tbody>
            </DataTable>
            )}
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
      {bulkDialog === "smart_scan" && (
        <BulkSmartScanDialog
          scope={allMatching ? bulkScope : { hostIds: scannableHosts.map((h) => h.id) }}
          count={allMatching ? bulkCount : scannableHosts.length}
          defaultStage={gapStage(activeFilter)}
          onClose={() => setBulkDialog(null)}
          onDone={() => {
            setBulkDialog(null);
            clearSelection();
          }}
        />
      )}
      {bulkDialog === "tags" && <BulkTagsDialog ids={addressIds} close={() => setBulkDialog(null)} done={clearSelection} />}
      {bulkDialog === "delete" && (
        <BulkDeleteDialog
          count={deleteRows.length}
          addresses={deleteRows.map((a) => a.ip_address)}
          deleting={isBulkDeleting}
          onClose={() => setBulkDialog(null)}
          onConfirm={() => void handleBulkDelete()}
        />
      )}
      {bulkDialog === "reclassify" && (
        <ReclassifyAllDialog
          filters={filterParams}
          count={pagination?.total_addresses ?? totalMatching}
          onClose={() => setBulkDialog(null)}
        />
      )}

      {bulkScanHosts !== null && (
        <RunScanModal
          initialTargets={Object.keys(bulkScanHosts)}
          targetHostIDs={bulkScanHosts}
          onClose={() => setBulkScanHosts(null)}
          onSubmitted={() => {
            setBulkScanHosts(null);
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
          onScan={(ip) => setScanTarget({ text: ip, owners: hostOwner(ip, selectedHost.id) })}
          onScanStarted={(scanId) =>
            setHostScan({ hostId: selectedHost.id ?? "", scanId, owners: hostOwner(selectedHost.ip_address, selectedHost.id) })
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
          listNav={listNav}
        />
      )}

      {selectedHost && hostScan && hostScan.hostId === selectedHost.id && (
        <HostScanPanel
          key={hostScan.scanId}
          scanId={hostScan.scanId}
          onClose={() => setHostScan(null)}
          onScanAgain={(targets) => setScanTarget({
            text: targets.join(", "), owners: selectedOwners(targets, hostScan.owners),
          })}
        />
      )}

      {/* After the panels, so the dialog stacks above the host panel. */}
      {scanTarget !== null && (
        <RunScanModal
          initialTarget={scanTarget.text}
          targetHostIDs={scanTarget.owners}
          onClose={() => setScanTarget(null)}
          onSubmitted={(scanId, started) => {
            // Started with a host panel open: follow the scan beside it.
            // A scan that could not be started stays pending; don't dock it.
            if (scanId && started && selectedHost?.id) {
              setHostScan({ hostId: selectedHost.id, scanId, owners: scanTarget.owners });
            }
          }}
        />
      )}
    </>
  );
}
