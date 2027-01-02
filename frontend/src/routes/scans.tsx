import { useScanDiff } from "../api/hooks/use-scan-diff";
import { useOpenItem } from "../hooks/use-open-item";
import { isBadRequest } from "../api/errors";
import { useState, useCallback, useEffect, useRef } from "react";
import { ScanLine, GitCompare, Search } from "lucide-react";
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
import { jobStatus } from "../lib/job-status";
import { Button } from "../components/button";
import { MAX_SCAN_TARGETS } from "../components/run-scan-modal";
import {
  useScan,
  useScans,
  type ScanSortColumn,
} from "../api/hooks/use-scans";
import {
  StatusBadge,
  Skeleton,
  ScanDetailPanel,
  PaginationBar,
  RunScanModal,
} from "../components";
import { countSummary, formatDuration, formatRelativeTime } from "../lib/utils";
import { cn, formatTargets } from "../lib/utils";
import {
  SCAN_ORIGIN_LABELS,
  scanOrigin,
  scanResultSummary,
} from "../lib/scan-origin";
import { ColumnToggle } from "../components/column-toggle";
import type { ColumnDef } from "../components/column-toggle";
import { ExportButton } from "../components/export-button";
import { useTableKeyNav } from "../hooks/use-table-key-nav";
import { useCan } from "../lib/permissions";
import { DEFAULT_PAGE_SIZE } from "../lib/pagination";

const SEARCH_DEBOUNCE_MS = 300;

type ScanStatus = "all" | "pending" | "running" | "completed" | "failed" | "stopped";

/** A stopped scan is stored as failed, so each of the two leaves out the other. */
function statusParams(status: ScanStatus) {
  if (status === "all") return {};
  if (status === "stopped") return { stopped: true };
  if (status === "failed") return { status, stopped: false };
  return { status };
}

const SCAN_COLUMNS: ColumnDef[] = [
  { key: "targets", label: "Targets", alwaysVisible: true },
  { key: "name", label: "Name" },
  { key: "status", label: "Status", alwaysVisible: true },
  { key: "origin", label: "Origin" },
  { key: "result", label: "Result" },
  { key: "ports", label: "Ports" },
  { key: "duration", label: "Duration" },
  { key: "started", label: "Started" },
];

function SkeletonRows({
  count,
  colVis,
}: {
  count: number;
  colVis: Record<string, boolean>;
}) {
  return (
    <>
      {Array.from({ length: count }).map((_, i) => (
        <tr key={i} className={tableStyles.row}>
          <Td className={tableStyles.checkCell} />
          <Td>
            <Skeleton className="h-3 w-40" />
          </Td>
          {colVis.name && (
            <Td>
              <Skeleton className="h-3 w-32" />
            </Td>
          )}
          <Td>
            <Skeleton className="h-4 w-20" />
          </Td>
          {colVis.origin && (
            <Td>
              <Skeleton className="h-3 w-16" />
            </Td>
          )}
          {colVis.result && (
            <Td>
              <Skeleton className="h-3 w-24" />
            </Td>
          )}
          {colVis.ports && (
            <Td>
              <Skeleton className="h-3 w-12" />
            </Td>
          )}
          {colVis.duration && (
            <Td>
              <Skeleton className="h-3 w-16" />
            </Td>
          )}
          {colVis.started && (
            <Td>
              <Skeleton className="h-3 w-20" />
            </Td>
          )}
        </tr>
      ))}
    </>
  );
}

function ResultCell({
  scan,
}: {
  scan: Parameters<typeof scanResultSummary>[0];
}) {
  const result = scanResultSummary(scan);
  if (!result) return <Td className="text-text-muted">—</Td>;
  return (
    <Td
      className={cn(
        "max-w-44 truncate tabular-nums",
        result.tone === "danger" ? "text-danger" : "text-text-secondary",
      )}
      title={result.text}
    >
      {result.text}
    </Td>
  );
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
  // Most scans on a busy instance are queued by smart scan or a schedule, so
  // the list starts with only the ones an operator started.
  const [hideAutomatic, setHideAutomatic] = useState(true);
  const [searchInput, setSearchInput] = useState("");
  const [nameSearch, setNameSearch] = useState("");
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
    Object.fromEntries(SCAN_COLUMNS.map((c) => [c.key, true])),
  );

  const toggleCol = useCallback((key: string) => {
    const col = SCAN_COLUMNS.find((c) => c.key === key);
    if (col?.alwaysVisible) return;
    setColVis((prev) => ({ ...prev, [key]: !prev[key] }));
  }, []);

  const handleStatusChange = useCallback((value: ScanStatus) => {
    void navigate({
      to: "/scans",
      search: (prev) => ({
        ...prev,
        status: value === "all" ? undefined : value,
        page: undefined,
      }),
      resetScroll: false,
    });
  }, [navigate]);

  // Debounce the search box so each keystroke is not a request.
  useEffect(() => {
    if (searchInput.trim() === nameSearch) return;
    const timer = setTimeout(() => {
      setNameSearch(searchInput.trim());
      setPage(1);
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [searchInput, nameSearch, setPage]);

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

  const queryParams = {
    page,
    page_size: pageSize,
    sort_by: sortBy,
    sort_order: sortOrder,
    ...statusParams(statusFilter),
    ...(hideAutomatic ? { hide_automatic: true } : {}),
    ...(nameSearch ? { search: nameSearch } : {}),
  };

  const filtered = hideAutomatic || statusFilter !== "all" || !!nameSearch;
  // The summary endpoint has no scan count. Request only one unfiltered row.
  const { data: overall } = useScans({ page_size: 1 }, filtered);
  const { data, isLoading, isError } = useScans(queryParams);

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

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: scans,
    onActivate: (scan) => openScan(scan.id),
    onEscape: closeDetail,
  });

  // +1 for the always-present checkbox column
  const visibleColCount =
    SCAN_COLUMNS.filter((c) => colVis[c.key] !== false).length + 1;

  // Reset keyboard focus when page/filters change
  useEffect(() => {
    setFocusedIndex(-1);
  }, [page, pageSize, statusFilter, hideAutomatic, nameSearch, sortBy, sortOrder, setFocusedIndex]);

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

  return (
    <>
      <div className="space-y-3">
        {/* Filter bar */}
        <div className={controlStyles.bar}>
          <div className="relative flex-1 min-w-40 max-w-sm">
            <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
            <input
              type="text"
              placeholder="Search by name or target…"
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              className={cn(controlStyles.field, "w-full pl-8")}
              aria-label="Search scans"
            />
          </div>

          <select
            value={statusFilter}
            onChange={(e) => handleStatusChange(e.target.value as ScanStatus)}
            className={controlStyles.field}
            aria-label="Filter by status"
          >
            <option value="all">All statuses</option>
            <option value="pending">Pending</option>
            <option value="running">Running</option>
            <option value="completed">Completed</option>
            <option value="failed">Failed</option>
            <option value="stopped">Stopped</option>
          </select>

          <label className="flex items-center gap-1.5 text-xs text-text-secondary cursor-pointer">
            <input
              type="checkbox"
              checked={hideAutomatic}
              onChange={(e) => {
                setHideAutomatic(e.target.checked);
                setPage(1);
              }}
              className="cursor-pointer"
            />
            Hide automatic scans
          </label>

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
            {canScan && (
              <Button
                onClick={() => setRunScanTargets(selectedTargets.join(", "))}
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
                {selectedTargets.length > 0
                  ? `Scan selected targets (${compareIds.size})`
                  : "New scan"}
              </Button>
            )}
            <ExportButton
              basePath="/api/v1/scans/export"
              params={{
                sort_by: sortBy,
                sort_order: sortOrder,
                ...statusParams(statusFilter),
                ...(hideAutomatic ? { hide_automatic: "true" } : {}),
                ...(nameSearch ? { search: nameSearch } : {}),
              }}
            />
            <ColumnToggle
              columns={SCAN_COLUMNS}
              visibility={colVis}
              onToggle={toggleCol}
            />
          </div>
        </div>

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
            <DataTable>
              <TableHead>
                <Th
                  className={tableStyles.checkCell}
                  aria-label="Select for comparison"
                />
                <Th>Targets</Th>
                {colVis.name && <Th>Name</Th>}
                <SortTh
                  label="Status"
                  column="status"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                />
                {colVis.origin && <Th>Origin</Th>}
                {colVis.result && <Th>Result</Th>}
                {colVis.ports && <Th>Ports</Th>}
                {colVis.duration && (
                  <SortTh
                    label="Duration"
                    column="duration"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
                {colVis.started && (
                  <SortTh
                    label="Started"
                    column="started_at"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                  />
                )}
              </TableHead>
              <tbody>
                {isError ? (
                  <TableMessage colSpan={visibleColCount} tone="danger">
                    Failed to load scans.
                  </TableMessage>
                ) : isLoading ? (
                  <SkeletonRows count={8} colVis={colVis} />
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
                          openScan(scan.id);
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
                        </Td>
                        <Td
                          className="font-mono text-text-secondary max-w-36 truncate"
                          title={scan.targets?.join(", ")}
                        >
                          {formatTargets(scan.targets)}
                        </Td>
                        {colVis.name && (
                          <Td
                            className="text-text-primary max-w-40 truncate"
                            title={scan.name || undefined}
                          >
                            {scan.name || "—"}
                          </Td>
                        )}
                        <Td>
                          <StatusBadge status={jobStatus(scan)} />
                        </Td>
                        {colVis.origin && (
                          <Td className="text-text-secondary whitespace-nowrap">
                            {SCAN_ORIGIN_LABELS[scanOrigin(scan)]}
                          </Td>
                        )}
                        {colVis.result && <ResultCell scan={scan} />}
                        {colVis.ports && (
                          <Td className="text-text-secondary tabular-nums">
                            {/* max-width on a table cell alone does not
                                reliably bound a long port list. */}
                            <div className="max-w-28 truncate" title={scan.ports_scanned ?? undefined}>
                              {scan.ports_scanned ?? "—"}
                            </div>
                          </Td>
                        )}
                        {colVis.duration && (
                          <Td className="text-text-muted">
                            {scan.duration_ms != null
                              ? formatDuration(scan.duration_ms)
                              : "—"}
                          </Td>
                        )}
                        {colVis.started && (
                          <Td className="text-text-muted whitespace-nowrap">
                            {scan.started_at
                              ? formatRelativeTime(scan.started_at)
                              : "—"}
                          </Td>
                        )}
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
