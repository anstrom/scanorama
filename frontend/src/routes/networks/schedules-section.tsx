import { useState, useCallback, useEffect } from "react";
import { Plus, X, Pencil, Play, Clock } from "lucide-react";
import { SortHeader } from "../../components/sort-header";
import type { SortOrder } from "../../components/sort-header";
import { Button } from "../../components/button";
import {
  useSchedules,
  useEnableSchedule,
  useDisableSchedule,
  useDeleteSchedule,
  useRunSchedule,
} from "../../api/hooks/use-schedules";
import { Skeleton, PaginationBar } from "../../components";
import {
  ScheduleFormModal,
  type ScheduleType,
} from "../../components/create-schedule-modal";
import { DISCOVERY_METHOD_LABELS } from "../../lib/discovery-methods";
import { useToast } from "../../components/toast-provider";
import {
  formatRelativeTime,
  formatAbsoluteTime,
  formatSchedulerTime,
  cn,
  describeCron,
} from "../../lib/utils";
import { ColumnToggle } from "../../components/column-toggle";
import type { ColumnDef } from "../../components/column-toggle";
import { useCan } from "../../lib/permissions";
import { tableStyles } from "../../lib/table-styles";
import { usePageClamp } from "../../hooks/use-page-clamp";
import { useTableKeyNav } from "../../hooks/use-table-key-nav";
import { SCHEDULE_TYPE_LABELS, type ScheduleResponse } from "./constants";
import { LastErrorIndicator, RunsSummary } from "./schedule-run-stats";
import { formatLastDuration, lastErrorOf } from "./schedule-run-format";

const PAGE_SIZE = 25;

// ── Column definitions ────────────────────────────────────────────────────────

const SCHEDULE_COLUMNS: ColumnDef[] = [
  { key: "name", label: "Name", alwaysVisible: true },
  { key: "schedule", label: "Schedule", alwaysVisible: true },
  { key: "status", label: "Status", alwaysVisible: true },
  { key: "profile", label: "Profile" },
  { key: "next_run", label: "Next Run" },
  { key: "last_run", label: "Last Run" },
  { key: "runs", label: "Runs" },
  { key: "last_duration", label: "Last Duration" },
];

type StatusFilter = "all" | "enabled" | "disabled";

// ── Helpers & badges ──────────────────────────────────────────────────────────

// schedulerTitle is a tooltip with the instant in scheduler time and, when it
// reads differently, in the browser's time.
function schedulerTitle(date: string, timezone?: string): string {
  const { scheduler, local } = formatSchedulerTime(date, timezone);
  return local
    ? `Scheduler time: ${scheduler}\nYour time: ${local}`
    : `Scheduler time: ${scheduler}`;
}

function NextRunText({ nextRun, timezone }: { nextRun: string; timezone?: string }) {
  const { scheduler, local } = formatSchedulerTime(nextRun, timezone);
  return (
    <span title={schedulerTitle(nextRun, timezone)}>
      {formatRelativeTime(nextRun, { future: true })}
      <span className="block">Scheduler time: {scheduler}</span>
      {local && <span className="block">Your time: {local}</span>}
    </span>
  );
}

export function ScheduleEnabledBadge({ enabled }: { enabled: boolean }) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[11px] font-medium",
        enabled
          ? "bg-success/15 text-success"
          : "bg-text-muted/15 text-text-muted",
      )}
    >
      {enabled ? "enabled" : "disabled"}
    </span>
  );
}

// ── Skeleton rows ─────────────────────────────────────────────────────────────

function SkeletonRows({ colVis }: { colVis: Record<string, boolean> }) {
  return (
    <>
      {Array.from({ length: 6 }).map((_, i) => (
        <tr key={i} className="border-b border-border">
          <td className="px-4 py-2.5">
            <Skeleton className="h-3 w-32" />
          </td>
          <td className="px-4 py-2.5">
            <Skeleton className="h-3 w-40" />
          </td>
          {colVis.next_run && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-20" />
            </td>
          )}
          {colVis.last_run && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-20" />
            </td>
          )}
          {colVis.runs && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-16" />
            </td>
          )}
          {colVis.last_duration && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-12" />
            </td>
          )}
          <td className="px-4 py-2.5">
            <Skeleton className="h-5 w-16 rounded" />
          </td>
          {colVis.profile && (
            <td className="px-4 py-2.5">
              <Skeleton className="h-3 w-28" />
            </td>
          )}
          <td className="px-4 py-2.5" />
        </tr>
      ))}
    </>
  );
}

// ── Run now ───────────────────────────────────────────────────────────────────

/**
 * Starts one run of the schedule now, with its stored settings. A disabled
 * schedule cannot run; the button says why.
 */
export function RunNowButton({
  schedule,
  compact = false,
}: {
  schedule: ScheduleResponse;
  compact?: boolean;
}) {
  const { mutateAsync: runSchedule, isPending } = useRunSchedule();
  const { toast } = useToast();
  const canRun = useCan("POST", `/schedules/${schedule.id ?? ""}/run`);
  const disabled = !schedule.enabled;
  const reason = disabled ? "Enable the schedule to run it" : "Run now";

  async function handleRun(e: React.MouseEvent) {
    // The row opens the detail panel on click; running must not.
    e.stopPropagation();
    try {
      await runSchedule(schedule.id ?? "");
      toast.success(`Started "${schedule.name ?? "schedule"}"`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Could not start the schedule.");
    }
  }

  if (!canRun) return null;
  if (compact) {
    return (
      <button
        type="button"
        onClick={(e) => void handleRun(e)}
        disabled={disabled || isPending}
        aria-label={`Run ${schedule.name ?? "schedule"} now`}
        title={reason}
        className={cn(
          "p-1 rounded text-text-muted transition-colors",
          "hover:text-accent hover:bg-surface-raised",
          "disabled:opacity-40 disabled:hover:text-text-muted disabled:hover:bg-transparent",
        )}
      >
        <Play className="h-3.5 w-3.5" />
      </button>
    );
  }
  return (
    <Button
      variant="secondary"
      onClick={(e) => void handleRun(e)}
      disabled={disabled}
      loading={isPending}
      title={reason}
      className="text-xs h-7 px-3"
    >
      <Play className="h-3 w-3 mr-1" />
      Run now
    </Button>
  );
}

/** What a schedule's run does, by type, in the detail panel. */
function ScheduleSettingsRows({ s }: { s: ScheduleResponse }) {
  const type = SCHEDULE_TYPE_LABELS[s.type ?? ""] ?? s.type ?? "—";
  if (s.type === "discovery") {
    return (
      <>
        <MetaRow label="Type" value={type} />
        <MetaRow label="Network" value={s.network_name ?? "—"} />
        <MetaRow
          label="Method"
          value={s.method ? (DISCOVERY_METHOD_LABELS[s.method] ?? s.method) : "Network default"}
        />
        <MetaRow label="Detect OS" value={s.detect_os ? "Yes" : "No"} />
      </>
    );
  }
  if (s.type === "smart_scan") {
    return (
      <>
        <MetaRow label="Type" value={type} />
        <MetaRow label="Network" value={s.network_cidr || "All networks"} />
        <MetaRow label="Score threshold" value={String(s.score_threshold || 80)} />
        <MetaRow
          label="Max staleness"
          value={s.max_staleness_hours ? `${s.max_staleness_hours} h` : "Off"}
        />
        <MetaRow label="Scans per run" value={s.limit ? String(s.limit) : "Default"} />
      </>
    );
  }
  return (
    <>
      <MetaRow label="Type" value={type} />
      <MetaRow label="Network" value={s.network_name ?? "—"} />
      <MetaRow
        label="Profile"
        value={!s.profile_id || s.profile_id === "auto" ? "Auto (by OS)" : s.profile_id}
      />
      <MetaRow label="Discover first" value={s.discover_first ? "Yes" : "No"} />
      <MetaRow label="Hosts" value={s.live_hosts_only ? "Up only" : "All known"} />
      <MetaRow
        label="OS families"
        value={s.os_family && s.os_family.length > 0 ? s.os_family.join(", ") : "Any"}
      />
      <MetaRow
        label="Max host age"
        value={s.max_age_hours ? `${s.max_age_hours} h` : "Any"}
      />
    </>
  );
}

// ── Meta row helper ───────────────────────────────────────────────────────────

function MetaRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="flex gap-2 text-xs">
      <span className="text-text-muted w-32 shrink-0">{label}</span>
      <span className="text-text-secondary break-all">{value ?? "—"}</span>
    </div>
  );
}

// ── Detail panel ──────────────────────────────────────────────────────────────

interface ScheduleDetailPanelProps {
  schedule: ScheduleResponse;
  onClose: () => void;
}

export function ScheduleDetailPanel({
  schedule: s,
  onClose,
}: ScheduleDetailPanelProps) {
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [showEditModal, setShowEditModal] = useState(false);

  const { toast } = useToast();

  const { mutateAsync: enableSchedule, isPending: isEnabling } =
    useEnableSchedule();
  const { mutateAsync: disableSchedule, isPending: isDisabling } =
    useDisableSchedule();
  const { mutateAsync: deleteSchedule, isPending: isDeleting } =
    useDeleteSchedule();

  const isToggling = isEnabling || isDisabling;
  const canRun = useCan("POST", `/schedules/${s.id ?? ""}/run`);
  const canToggle = useCan(
    "POST",
    `/schedules/${s.id ?? ""}/${s.enabled ? "disable" : "enable"}`,
  );
  const canEdit = useCan("PUT", `/schedules/${s.id ?? ""}`);
  const canDelete = useCan("DELETE", `/schedules/${s.id ?? ""}`);

  async function handleToggleEnabled() {
    setActionError(null);
    try {
      if (s.enabled) {
        await disableSchedule(s.id ?? "");
        toast.success("Schedule disabled");
      } else {
        await enableSchedule(s.id ?? "");
        toast.success("Schedule enabled");
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Action failed.";
      setActionError(msg);
      toast.error(msg);
    }
  }

  async function handleDelete() {
    setActionError(null);
    try {
      await deleteSchedule(s.id ?? "");
      toast.success("Schedule deleted");
      onClose();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Delete failed.";
      setActionError(msg);
      setShowDeleteConfirm(false);
      toast.error(msg);
    }
  }

  return (
    <>
      {/* Backdrop */}
      <div
        className="fixed inset-0 bg-black/40 z-40"
        onClick={onClose}
        aria-hidden="true"
      />

      {/* Panel */}
      <div
        role="dialog"
        aria-label="Schedule details"
        className={cn(
          "fixed top-0 right-0 bottom-0 z-50",
          "w-full max-w-110",
          "bg-surface border-l border-border",
          "flex flex-col overflow-hidden",
          "shadow-xl",
        )}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-xs text-text-muted">Schedule</p>
            <div className="flex items-center gap-2 min-w-0">
              <h2 className="text-sm font-semibold text-text-primary truncate">
                {s.name ?? "—"}
              </h2>
              <ScheduleEnabledBadge enabled={s.enabled ?? false} />
            </div>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close panel"
            className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors shrink-0 mt-0.5"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Action bar */}
        {(canRun || canToggle || canEdit || canDelete) && (
          <div className="flex items-center gap-2 px-5 py-3 border-b border-border shrink-0">
            <RunNowButton schedule={s} />

            {canToggle && (
              <Button
                variant="secondary"
                onClick={() => void handleToggleEnabled()}
                loading={isToggling}
                className="text-xs h-7 px-3"
              >
                {s.enabled ? "Disable" : "Enable"}
              </Button>
            )}

            {canEdit && (
              <Button
                variant="secondary"
                onClick={() => setShowEditModal(true)}
                className="text-xs h-7 px-3"
              >
                <Pencil className="h-3 w-3 mr-1" />
                Edit
              </Button>
            )}

            {!canDelete ? null : !showDeleteConfirm ? (
              <Button
                variant="danger"
                onClick={() => setShowDeleteConfirm(true)}
                className="text-xs h-7 px-3"
              >
                Delete
              </Button>
            ) : (
              <div className="flex items-center gap-2">
                <span className="text-xs text-text-muted">Confirm delete?</span>
                <Button
                  variant="danger"
                  onClick={() => void handleDelete()}
                  loading={isDeleting}
                  className="text-xs h-7 px-3"
                >
                  Yes, delete
                </Button>
                <Button
                  variant="secondary"
                  onClick={() => setShowDeleteConfirm(false)}
                  className="text-xs h-7 px-3"
                >
                  Cancel
                </Button>
              </div>
            )}
          </div>
        )}

        {/* Inline error */}
        {actionError && (
          <div className="px-5 py-2 shrink-0">
            <p role="alert" className="text-xs text-danger">
              {actionError}
            </p>
          </div>
        )}

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-5">
          {/* Cron */}
          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Cron
            </h3>
            <MetaRow
              label="Expression"
              value={
                s.cron_expr ? (
                  <span title={s.cron_expr} className="font-mono">
                    {describeCron(s.cron_expr)}
                  </span>
                ) : (
                  "—"
                )
              }
            />
            <MetaRow
              label="Raw"
              value={
                s.cron_expr ? (
                  <span className="font-mono">{s.cron_expr}</span>
                ) : (
                  "—"
                )
              }
            />
          </section>

          {/* Schedule timings */}
          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Schedule
            </h3>
            <MetaRow
              label="Next run"
              value={
                s.next_run ? (
                  <NextRunText nextRun={s.next_run} timezone={s.timezone} />
                ) : (
                  "—"
                )
              }
            />
            <MetaRow
              label="Last run"
              value={s.last_run ? formatRelativeTime(s.last_run) : "—"}
            />
          </section>

          {/* Run history */}
          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Run history
            </h3>
            <MetaRow label="Runs" value={String(s.run_count ?? 0)} />
            <MetaRow label="Succeeded" value={String(s.success_count ?? 0)} />
            <MetaRow
              label="Failed"
              value={
                (s.error_count ?? 0) > 0 ? (
                  <span className="text-danger font-medium">{s.error_count}</span>
                ) : (
                  "0"
                )
              }
            />
            <MetaRow label="Last duration" value={formatLastDuration(s.last_duration)} />
            {lastErrorOf(s) && (
              <div role="alert" className="rounded border border-danger/30 bg-danger/10 px-3 py-2">
                <p className="text-xs font-medium text-danger">Last error</p>
                <p className="mt-0.5 text-xs text-text-secondary break-words whitespace-pre-wrap">
                  {lastErrorOf(s)}
                </p>
              </div>
            )}
          </section>

          {/* Settings */}
          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Settings
            </h3>
            <ScheduleSettingsRows s={s} />
          </section>

          {/* Timestamps */}
          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Timestamps
            </h3>
            <MetaRow
              label="Created"
              value={s.created_at ? formatAbsoluteTime(s.created_at) : "—"}
            />
            <MetaRow
              label="Updated"
              value={s.updated_at ? formatAbsoluteTime(s.updated_at) : "—"}
            />
          </section>
        </div>
      </div>

      {/* Edit modal */}
      {showEditModal && (
        <ScheduleFormModal
          mode="edit"
          initial={{
            id: s.id,
            name: s.name,
            cron_expr: s.cron_expr,
            network_id: s.network_id,
            type: s.type as ScheduleType,
            enabled: s.enabled,
            settings: {
              method: s.method,
              detect_os: s.detect_os,
              live_hosts_only: s.live_hosts_only,
              profile_id: s.profile_id,
              os_family: s.os_family,
              max_age_hours: s.max_age_hours,
              discover_first: s.discover_first,
              score_threshold: s.score_threshold,
              max_staleness_hours: s.max_staleness_hours,
              network_cidr: s.network_cidr,
              limit: s.limit,
            },
          }}
          onClose={() => setShowEditModal(false)}
          onSaved={() => setShowEditModal(false)}
        />
      )}
    </>
  );
}

// ── All-networks schedules section ────────────────────────────────────────────

export function SchedulesSection() {
  const [page, setPage] = useState(1);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [sortBy, setSortBy] = useState("name");
  const [sortOrder, setSortOrder] = useState<SortOrder>("asc");
  const [selectedScheduleId, setSelectedScheduleId] = useState<string | null>(
    null,
  );
  const [showCreateModal, setShowCreateModal] = useState(false);
  const canCreate = useCan("POST", "/schedules");
  const [colVis, setColVis] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(SCHEDULE_COLUMNS.map((c) => [c.key, true])),
  );

  const toggleCol = useCallback((key: string) => {
    const col = SCHEDULE_COLUMNS.find((c) => c.key === key);
    if (col?.alwaysVisible) return;
    setColVis((prev) => ({ ...prev, [key]: !prev[key] }));
  }, []);

  const visibleColCount =
    SCHEDULE_COLUMNS.filter((c) => colVis[c.key] !== false).length + 1; // +1 for actions

  const handleSort = useCallback(
    (column: string) => {
      if (sortBy === column) {
        setSortOrder((o) => (o === "asc" ? "desc" : "asc"));
      } else {
        setSortBy(column);
        setSortOrder("asc");
      }
      setPage(1);
    },
    [sortBy],
  );

  const queryParams = {
    page,
    page_size: PAGE_SIZE,
    sort_by: sortBy,
    sort_order: sortOrder,
    ...(statusFilter === "enabled" ? { enabled: true } : {}),
    ...(statusFilter === "disabled" ? { enabled: false } : {}),
  };

  const { data, isLoading, isFetching, isError } = useSchedules(queryParams);
  usePageClamp(page, setPage, { data, isFetching });

  const schedules = data?.data ?? [];
  const selectedSchedule =
    selectedScheduleId != null
      ? (schedules.find((row) => row.id === selectedScheduleId) ?? null)
      : null;
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 1;

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: schedules,
    onActivate: (schedule) => setSelectedScheduleId(schedule.id ?? null),
  });

  // Sorted from a header inside the table, the highlight would sit on another row.
  useEffect(() => {
    setFocusedIndex(-1);
  }, [sortBy, sortOrder, setFocusedIndex]);

  function handleStatusFilterChange(value: string) {
    setStatusFilter(value as StatusFilter);
    setPage(1);
  }

  return (
    <div className="space-y-3">
      {/* Header & toolbar */}
      <div className="flex flex-wrap items-center gap-3">
        <h2 className="text-sm font-medium text-text-primary flex items-center gap-2">
          <Clock className="h-4 w-4 text-text-muted" />
          Schedules
        </h2>

        <select
          value={statusFilter}
          onChange={(e) => handleStatusFilterChange(e.target.value)}
          aria-label="Filter by status"
          className={cn(
            "px-3 py-1.5 text-xs rounded border border-border",
            "bg-surface text-text-primary",
            "focus:outline-none focus:ring-1 focus:ring-border",
          )}
        >
          <option value="all">All</option>
          <option value="enabled">Enabled</option>
          <option value="disabled">Disabled</option>
        </select>

        <div className="flex-1" />

        {/* Column toggle */}
        <ColumnToggle
          columns={SCHEDULE_COLUMNS}
          visibility={colVis}
          onToggle={toggleCol}
        />

        {canCreate && (
          <Button
            onClick={() => setShowCreateModal(true)}
            variant="secondary"
            className="text-xs h-7 px-3"
          >
            <Plus className="h-3 w-3 mr-1" />
            Create schedule
          </Button>
        )}
      </div>

      {/* Table */}
      <div className="bg-surface rounded-lg border border-border overflow-hidden">
        <div
          {...containerProps}
          aria-label="Schedules table"
          className={cn(tableStyles.scroll, tableStyles.region)}
        >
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
                  label="Cron"
                  column="cron_expression"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                  className="px-4 py-2.5"
                />
                {colVis.next_run && (
                  <SortHeader
                    label="Next Run"
                    column="next_run"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                    className="px-4 py-2.5"
                  />
                )}
                {colVis.last_run && (
                  <SortHeader
                    label="Last Run"
                    column="last_run"
                    sortBy={sortBy}
                    sortOrder={sortOrder}
                    onSort={handleSort}
                    className="px-4 py-2.5"
                  />
                )}
                {colVis.runs && (
                  <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                    Runs
                  </th>
                )}
                {colVis.last_duration && (
                  <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                    Last Duration
                  </th>
                )}
                <SortHeader
                  label="Status"
                  column="enabled"
                  sortBy={sortBy}
                  sortOrder={sortOrder}
                  onSort={handleSort}
                  className="px-4 py-2.5"
                />
                {colVis.profile && (
                  <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">
                    Network
                  </th>
                )}
                <th className="px-2 py-2.5 w-10">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {isLoading ? (
                <SkeletonRows colVis={colVis} />
              ) : isError ? (
                <tr>
                  <td
                    colSpan={visibleColCount}
                    className="px-4 py-8 text-center text-danger"
                  >
                    Failed to load schedules.
                  </td>
                </tr>
              ) : schedules.length === 0 ? (
                <tr>
                  <td
                    colSpan={visibleColCount}
                    className="px-4 py-8 text-center text-text-muted"
                  >
                    No schedules found.
                  </td>
                </tr>
              ) : (
                schedules.map((schedule, idx) => {
                  // A smart scan targets a CIDR (or every network), not a saved network.
                  const targetDisplay =
                    schedule.type === "smart_scan"
                      ? schedule.network_cidr || "All networks"
                      : (schedule.network_name ?? "—");

                  return (
                    <tr
                      key={schedule.id}
                      {...rowProps(idx)}
                      onClick={() => {
                        setSelectedScheduleId(schedule.id ?? null);
                        setFocusedIndex(idx);
                      }}
                      className={cn(
                        "border-b border-border/50 last:border-0 cursor-pointer transition-colors",
                        "hover:bg-surface-raised/50",
                        selectedScheduleId === schedule.id && "bg-accent/8",
                        isFocused(idx) && tableStyles.rowFocused,
                      )}
                    >
                      <td className="px-4 py-2.5 text-text-primary font-medium truncate max-w-45">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            setSelectedScheduleId(schedule.id ?? null);
                          }}
                          className="inline-flex items-center gap-1.5 max-w-full text-left hover:text-accent focus:outline-none focus-visible:underline cursor-pointer"
                        >
                          <span className="truncate">{schedule.name ?? "—"}</span>
                          <LastErrorIndicator schedule={schedule} />
                        </button>
                      </td>
                      <td
                        className="px-4 py-2.5 text-text-secondary font-mono whitespace-nowrap"
                        title={schedule.cron_expr}
                      >
                        {schedule.cron_expr
                          ? describeCron(schedule.cron_expr)
                          : "—"}
                      </td>
                      {colVis.next_run && (
                        <td
                          className="px-4 py-2.5 text-text-muted whitespace-nowrap"
                          title={
                            schedule.next_run
                              ? schedulerTitle(schedule.next_run, schedule.timezone)
                              : undefined
                          }
                        >
                          {schedule.next_run
                            ? formatRelativeTime(schedule.next_run, { future: true })
                            : "—"}
                        </td>
                      )}
                      {colVis.last_run && (
                        <td className="px-4 py-2.5 text-text-muted whitespace-nowrap">
                          {schedule.last_run
                            ? formatRelativeTime(schedule.last_run)
                            : "—"}
                        </td>
                      )}
                      {colVis.runs && (
                        <td className="px-4 py-2.5 text-text-secondary whitespace-nowrap">
                          <RunsSummary schedule={schedule} />
                        </td>
                      )}
                      {colVis.last_duration && (
                        <td className="px-4 py-2.5 text-text-secondary whitespace-nowrap">
                          {formatLastDuration(schedule.last_duration)}
                        </td>
                      )}
                      <td className="px-4 py-2.5">
                        <ScheduleEnabledBadge
                          enabled={schedule.enabled ?? false}
                        />
                      </td>
                      {colVis.profile && (
                        <td className="px-4 py-2.5 text-text-secondary font-mono whitespace-nowrap">
                          {targetDisplay}
                        </td>
                      )}
                      <td className="px-2 py-1.5 text-right">
                        <RunNowButton schedule={schedule} compact />
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>

        {/* Pagination */}
        {!isLoading && schedules.length > 0 && totalPages > 1 && (
          <div className="px-4 pb-3">
            <PaginationBar
              page={page}
              totalPages={totalPages}
              onPrev={() => setPage((p) => Math.max(1, p - 1))}
              onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
            />
          </div>
        )}
      </div>

      {/* Schedule detail panel */}
      {selectedSchedule && (
        <ScheduleDetailPanel
          schedule={selectedSchedule}
          onClose={() => setSelectedScheduleId(null)}
        />
      )}

      {/* Create schedule modal */}
      {showCreateModal && (
        <ScheduleFormModal
          mode="create"
          onClose={() => setShowCreateModal(false)}
        />
      )}
    </div>
  );
}
