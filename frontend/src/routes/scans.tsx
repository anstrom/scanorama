import { useScanDiff } from "../api/hooks/use-scan-diff";
import { useOpenItem } from "../hooks/use-open-item";
import { isBadRequest } from "../api/errors";
import { useState, useCallback, useEffect, useRef } from "react";
import { Bot, Columns3, Download, GitCompare, ScanLine, Search } from "lucide-react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import type { SortOrder } from "../components/sort-header";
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
import { isCombined } from "../lib/scan-row";
import { downloadExport } from "../lib/export-url";
import type { ExportFormat } from "../lib/export-url";
import { useUrlText } from "../lib/url-state";
import type { HandlersScanResponse } from "../api/generated";
import { Button } from "../components/button";
import { MAX_SCAN_TARGETS } from "../components/run-scan-modal";
import {
  useScan,
  useScans,
  type ScanSortColumn,
} from "../api/hooks/use-scans";
import {
  ScanDetailPanel,
  PaginationBar,
  RunScanModal,
} from "../components";
import { cn, countSummary } from "../lib/utils";
import { ColumnChoices } from "../components/column-choices";
import { FiltersButton } from "../components/filters-button";
import { MoreMenu } from "../components/more-menu";
import type { MoreMenuItem } from "../components/more-menu";
import { useTableKeyNav } from "../hooks/use-table-key-nav";
import { useMediaQuery } from "../hooks/use-media-query";
import { useCan } from "../lib/permissions";
import { DEFAULT_PAGE_SIZE } from "../lib/pagination";
import { FilterChip } from "./hosts/filter-chip";
import { SCAN_COLUMNS, WIDE_ONLY } from "./scans/columns";
import { ScanCells, ScanEntry, SkeletonRows } from "./scans/scan-row";

type ScanKind = "smart" | "device" | "network";
type ScanStatus = "all" | "pending" | "running" | "completed" | "failed" | "stopped";

/** A stopped scan is stored as failed, so each of the two leaves out the other. */
function statusParams(status: ScanStatus) {
  if (status === "all") return {};
  if (status === "stopped") return { stopped: true };
  if (status === "failed") return { status, stopped: false };
  return { status };
}

// ──────────────────────────────────────────────
// Main page
// ──────────────────────────────────────────────

const MAX_COMPARE = 2;

export function ScansPage() {
  const navigate = useNavigate({ from: "/scans" });
  const search = useSearch({ from: "/scans" });
  const page = search.page ?? 1;
  const pageSize = search.size ?? DEFAULT_PAGE_SIZE;
  const statusFilter = search.status ?? "all";
  const setPage = useCallback((next: number, replace = false) => {
    void navigate({
      to: "/scans",
      search: (prev) => ({ ...prev, page: next > 1 ? next : undefined }),
      replace,
      resetScroll: !replace,
    });
  }, [navigate]);
  const kind = search.kind;
  const nameSearch = search.q ?? "";
  // Most scans on a busy instance are queued by smart scan or a schedule, so
  // the list starts with only the ones an operator started.
  const hideAutomatic = search.automatic !== "shown";
  const phone = !useMediaQuery("(min-width: 640px)");
  const [showFilters, setShowFilters] = useState(false);
  const [sortBy, setSortBy] = useState<ScanSortColumn>("created_at");
  const [sortOrder, setSortOrder] = useState<SortOrder>("desc");
  // /scans?scan=<id> opens that scan's detail, e.g. from a host's scan history.
  const {
    openId: selectedScanId,
    openItem: openScan,
    closeItem: closeDetail,
  } = useOpenItem("/scans");
  // The run-scan dialog: null when closed, else the targets to prefill
  // ("" for a blank dialog).
  const [runScanTargets, setRunScanTargets] = useState<string | null>(null);
  const canScan = useCan("POST", "/scans");
  const [compareIds, setCompareIds] = useState<Set<string>>(new Set());
  const [tickedTargets, setTickedTargets] = useState<Record<string, string[]>>(
    {},
  );
  const [colVis, setColVis] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(SCAN_COLUMNS.map((c) => [c.key, c.defaultVisible ?? true])),
  );

  const toggleCol = useCallback((key: string) => {
    const col = SCAN_COLUMNS.find((c) => c.key === key);
    if (col?.alwaysVisible) return;
    setColVis((prev) => ({ ...prev, [key]: !prev[key] }));
  }, []);

  // Any other set of scans starts at its first page.
  const setFilter = useCallback((patch: {
    status?: Exclude<ScanStatus, "all">; kind?: ScanKind; automatic?: "shown"; q?: string;
  }, replace = false) => {
    void navigate({
      to: "/scans",
      search: (prev) => ({ ...prev, ...patch, page: undefined }),
      replace,
      resetScroll: false,
    });
  }, [navigate]);
  const commitSearch = useCallback(
    (text: string) => setFilter({ q: text.trim() || undefined }, true),
    [setFilter],
  );
  const [searchInput, setSearchInput] = useUrlText(nameSearch, commitSearch);

  const handleSort = useCallback(
    (column: ScanSortColumn) => {
      if (sortBy === column) {
        setSortOrder((o) => (o === "asc" ? "desc" : "asc"));
      } else {
        setSortBy(column);
        setSortOrder("desc");
      }
      setPage(1);
    },
    [sortBy, setPage],
  );

  const toggleCompare = useCallback((id: string) => {
    setCompareIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else if (next.size < MAX_COMPARE) {
        next.add(id);
      }
      return next;
    });
  }, []);

  // Target strings can be aliases or ranges. Let the server resolve the hosts
  // and reuse the cached diff on the comparison page.
  const baselineCheckbox = useRef<HTMLInputElement>(null);
  const [a, b] = [...compareIds];
  const diff = useScanDiff(a, b);
  function handleCompare() {
    if (a && b && diff.isSuccess) {
      void navigate({ to: "/scans/diff", search: { a, b } });
    }
  }

  const listParams = {
    // The steps of one Smart Scan are one row.
    combine_smart_scans: true,
    sort_by: sortBy,
    sort_order: sortOrder,
    ...statusParams(statusFilter),
    ...(kind ? { kind } : {}),
    ...(hideAutomatic ? { hide_automatic: true } : {}),
    ...(nameSearch ? { search: nameSearch } : {}),
  };

  const filtered = hideAutomatic || statusFilter !== "all" || !!kind || !!nameSearch;
  // The summary endpoint has no scan count. Request only one unfiltered row.
  const { data: overall } = useScans({ page_size: 1, combine_smart_scans: true }, filtered);
  const { data, isLoading, isError } = useScans({ page, page_size: pageSize, ...listParams });

  const scans = data?.data ?? [];
  // Targets of the ticked scans, merged without duplicates, to prefill
  // "New scan". Recorded when a box is ticked, so a selection kept across
  // pages still has its targets.
  const selectedTargets = [
    ...new Set(
      [...compareIds].flatMap((id) =>
        (tickedTargets[id] ?? []).filter(Boolean),
      ),
    ),
  ];
  const tooManyTargets = selectedTargets.length > MAX_SCAN_TARGETS;
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 0;

  const summary = countSummary(
    pagination?.total_items ?? scans.length,
    filtered ? overall?.pagination?.total_items : undefined,
    "scan",
  );

  // A scan opened by ?scan=<id> may not be on the current page; fetch it.
  const pageScan = selectedScanId
    ? scans.find((s) => s.id === selectedScanId)
    : undefined;
  const { data: fetchedScan } = useScan(
    selectedScanId && !pageScan && !isLoading ? selectedScanId : "",
  );

  // A Smart Scan opens its host: with its report while that is stored, else
  // with its last scan. Without the host, the last scan is what is left to show.
  function openRow(scan: HandlersScanResponse) {
    if (!isCombined(scan)) {
      openScan(scan.id);
      return;
    }
    const { run, last_scan_id: lastScan } = scan.smart_scan ?? {};
    if (scan.host?.id) {
      void navigate({ to: "/hosts", search: { hostId: scan.host.id, ...(run ? { run: scan.id } : { scan: lastScan }) } });
    } else if (lastScan) {
      openScan(lastScan);
    }
  }

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: scans,
    onActivate: openRow,
    onEscape: closeDetail,
  });

  // +1 for the always-present checkbox column
  const visibleColCount =
    (phone ? 1 : SCAN_COLUMNS.filter((c) => colVis[c.key]).length) + 1;

  // Reset keyboard focus when page/filters change
  useEffect(() => {
    setFocusedIndex(-1);
  }, [page, pageSize, statusFilter, kind, hideAutomatic, nameSearch, sortBy, sortOrder, setFocusedIndex]);

  // Replace out-of-range links so Back skips the invalid page.
  useEffect(() => {
    if (!isLoading && pagination && page > Math.max(1, totalPages)) {
      setPage(Math.max(1, totalPages), true);
    }
  }, [isLoading, page, pagination, totalPages, setPage]);

  // Open the new-scan modal when the keyboard shortcut `n` fires on this
  // page, unless the session may not start scans.
  useEffect(() => {
    if (!canScan) return;
    function handleNewScanRequested() {
      setRunScanTargets("");
    }
    document.addEventListener("new-scan-requested", handleNewScanRequested);
    return () =>
      document.removeEventListener("new-scan-requested", handleNewScanRequested);
  }, [canScan]);

  const newScan = () => setRunScanTargets(selectedTargets.join(", "));
  const newScanLabel = selectedTargets.length > 0 ? `Scan selected targets (${compareIds.size})` : "New scan";
  const exportAs = (format: ExportFormat) => () => downloadExport("/api/v1/scans/export", listParams, format);
  // A phone's bar has room for it only in the menu, until scans are selected.
  const newScanInMenu = phone && compareIds.size === 0;
  const moreItems: MoreMenuItem[] = [
    ...(canScan && newScanInMenu ? [{ label: newScanLabel, icon: ScanLine, onSelect: newScan }] : []),
    ...(!phone ? [{
      label: "Choose columns",
      icon: Columns3,
      panel: <ColumnChoices columns={SCAN_COLUMNS} visibility={colVis} onToggle={toggleCol} />,
    }] : []),
    ...(!hideAutomatic ? [{
      label: "Hide automatic scans", icon: Bot, onSelect: () => setFilter({ automatic: undefined }),
    }] : []),
    { label: "Export as CSV", icon: Download, onSelect: exportAs("csv") },
    { label: "Export as JSON", icon: Download, onSelect: exportAs("json") },
  ];
  const filterCount = (statusFilter === "all" ? 0 : 1) + (kind ? 1 : 0);

  return (
    <>
      <div className="space-y-3">
        {/* Filter bar */}
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-36 max-w-sm flex-1">
            <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
            <input
              type="text"
              placeholder="Search device, address or scan name"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              className={cn(controlStyles.field, "w-full pl-8")}
              aria-label="Search scans"
            />
          </div>

          {phone && (
            <FiltersButton
              count={filterCount}
              open={showFilters}
              panelId="scan-filters"
              onClick={() => setShowFilters((open) => !open)}
            />
          )}
          {(!phone || showFilters) && (
            <div id="scan-filters" className="flex flex-wrap items-center gap-2 max-sm:order-last max-sm:w-full">
              <select
                value={statusFilter}
                onChange={(e) => {
                  const value = e.target.value as ScanStatus;
                  setFilter({ status: value === "all" ? undefined : value });
                }}
                className={cn(controlStyles.field, "max-sm:flex-1")}
                aria-label="Filter by status"
              >
                <option value="all">Any status</option>
                <option value="pending">Waiting</option>
                <option value="running">Running</option>
                <option value="completed">Done</option>
                <option value="failed">Failed</option>
                <option value="stopped">Stopped</option>
              </select>
              <select
                value={kind ?? ""}
                onChange={(e) => setFilter({ kind: (e.target.value || undefined) as ScanKind | undefined })}
                className={cn(controlStyles.field, "max-sm:flex-1")}
                aria-label="Filter by kind"
              >
                <option value="">All kinds</option>
                <option value="smart">Smart Scans</option>
                <option value="device">One device</option>
                <option value="network">Several devices</option>
              </select>
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 sm:ml-auto">
            {compareIds.size === MAX_COMPARE && (
              <Button
                onClick={handleCompare}
                disabled={!diff.isSuccess}
                icon={<GitCompare className="h-3.5 w-3.5" />}
                variant="secondary"
              >
                Compare
              </Button>
            )}
            {compareIds.size > 0 && (
              <Button variant="ghost" onClick={() => setCompareIds(new Set())}>
                Clear selection
              </Button>
            )}
            <MoreMenu items={moreItems} />
            {canScan && !newScanInMenu && (
              <Button
                onClick={newScan}
                disabled={tooManyTargets}
                icon={<ScanLine className="h-3.5 w-3.5" />}
                title={
                  tooManyTargets
                    ? `This scan has ${selectedTargets.length} targets; a scan takes at most ${MAX_SCAN_TARGETS}. Scan the network from the Networks page instead.`
                    : selectedTargets.length > 0
                      ? `Prefilled with the targets of the ${compareIds.size} selected scan${compareIds.size === 1 ? "" : "s"}`
                      : undefined
                }
              >
                {newScanLabel}
              </Button>
            )}
          </div>
        </div>

        {hideAutomatic && (
          <FilterChip clearLabel="Show automatic scans" onClear={() => setFilter({ automatic: "shown" })}>
            Automatic scans hidden
          </FilterChip>
        )}

        {a && b && diff.isPending && (
          <p role="status" className="text-sm text-text-muted">Checking comparison…</p>
        )}
        {a && b && diff.isError && (
          <div role="alert" className="flex items-center gap-3 text-sm text-danger">
            {isBadRequest(diff.error)
              ? diff.error.message || "Choose two completed scans of the same host."
              : "Unable to load the comparison."}
            <Button
              variant="secondary"
              onClick={() => {
                toggleCompare(b);
                baselineCheckbox.current?.focus();
              }}
            >
              Choose another scan
            </Button>
            {!isBadRequest(diff.error) && (
              <Button variant="secondary" onClick={() => void diff.refetch()}>Retry</Button>
            )}
          </div>
        )}

        {/* Table card */}
        <TableCard
          footer={
            !isLoading &&
            pagination && (totalPages === 0 ? (
              <p className="border-t border-border pt-2 text-xs text-text-muted">{summary}</p>
            ) : (
              <PaginationBar
                page={page}
                totalPages={totalPages}
                summary={summary}
                pageSize={pageSize}
                onPageSizeChange={(size) => void navigate({
                  to: "/scans",
                  search: (prev) => ({
                    ...prev, page: undefined, size: size === DEFAULT_PAGE_SIZE ? undefined : size,
                  }),
                })}
                onPrev={() => setPage(page - 1)}
                onNext={() => setPage(page + 1)}
                className="pt-2"
              />
            ))
          }
        >
          {/* Keyboard-navigable container */}
          <div
            {...containerProps}
            className={tableStyles.region}
            aria-label="Scans table"
          >
            <DataTable className={phone ? "table-fixed" : undefined}>
              {!phone && (
                <TableHead>
                  <Th
                    className={tableStyles.checkCell}
                    aria-label="Select for comparison"
                  />
                  <Th>What</Th>
                  {colVis.scan && <Th>Scan</Th>}
                  <SortTh
                    label="Result"
                    column="status"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                  {colVis.started_by && <Th className={WIDE_ONLY}>Started by</Th>}
                  {colVis.started && (
                    <SortTh
                      label="Started"
                      column="started_at"
                      sortBy={sortBy}
                      sortOrder={sortOrder}
                      onSort={handleSort}
                    />
                  )}
                  {colVis.took && (
                    <SortTh
                      label="Took"
                      column="duration"
                      sortBy={sortBy}
                      sortOrder={sortOrder}
                      onSort={handleSort}
                      className={cn("text-right", WIDE_ONLY)}
                    />
                  )}
                  {colVis.name && <Th>Scan name</Th>}
                  {colVis.ports && <Th>Ports</Th>}
                </TableHead>
              )}
              <tbody>
                {isError ? (
                  <TableMessage colSpan={visibleColCount} tone="danger">
                    Failed to load scans.
                  </TableMessage>
                ) : isLoading ? (
                  <SkeletonRows count={8} colVis={colVis} phone={phone} />
                ) : scans.length === 0 ? (
                  <TableMessage colSpan={visibleColCount}>
                    {hideAutomatic ? "No scans found. Automatic scans are hidden." : "No scans found."}
                  </TableMessage>
                ) : (
                  scans.map((scan, idx) => {
                    const id = scan.id ?? "";
                    const isCompleted = scan.status === "completed";
                    const isChecked = compareIds.has(id);
                    const isDisabled =
                      !isCompleted ||
                      (!isChecked && compareIds.size >= MAX_COMPARE);
                    return (
                      <tr
                        key={scan.id}
                        {...rowProps(idx)}
                        onClick={() => {
                          openRow(scan);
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
                          {!isCombined(scan) && (
                            <input
                              ref={id === a ? baselineCheckbox : undefined}
                              type="checkbox"
                              checked={isChecked}
                              disabled={isDisabled}
                              onChange={() => {
                                toggleCompare(id);
                                setTickedTargets((prev) => ({
                                  ...prev,
                                  [id]: scan.targets ?? [],
                                }));
                              }}
                              aria-label={`Select scan ${id} for comparison`}
                              className="cursor-pointer disabled:cursor-not-allowed"
                            />
                          )}
                        </Td>
                        {phone ? <ScanEntry scan={scan} /> : <ScanCells scan={scan} colVis={colVis} />}
                      </tr>
                    );
                  })
                )}
              </tbody>
            </DataTable>
          </div>
        </TableCard>
      </div>

      {/* Detail panel */}
      {(() => {
        const liveScan = pageScan ?? (selectedScanId ? fetchedScan : null);
        return liveScan ? (
          <ScanDetailPanel
            // Another scan starts with a fresh panel: no delete confirmation
            // carries over.
            key={liveScan.id}
            scan={liveScan}
            onClose={closeDetail}
            onScanAgain={(targets) => setRunScanTargets(targets.join(", "))}
            onDeleted={(id) =>
              setCompareIds((prev) => {
                if (!prev.has(id)) return prev;
                const next = new Set(prev);
                next.delete(id);
                return next;
              })
            }
          />
        ) : null;
      })()}

      {/* Run scan modal */}
      {runScanTargets !== null && (
        <RunScanModal
          initialTarget={runScanTargets}
          onClose={() => setRunScanTargets(null)}
        />
      )}
    </>
  );
}
