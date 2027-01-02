import { useState } from "react";
import { usePagination } from "../hooks/use-pagination";
import { showPagination } from "../lib/pagination";
import { X, Plus, ArrowRight, GitCompare } from "lucide-react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useToast } from "../components/toast-provider";
import { DISCOVERY_METHOD_LABELS } from "../lib/discovery-methods";
import { Button } from "../components/button";
import { DetailDrawer } from "../components/detail-drawer";
import {
  useDiscoveryJobs,
  useDiscoveryJob,
  useDiscoveryDiff,
  useDiscoveryCompare,
  useStartDiscovery,
  useStopDiscovery,
} from "../api/hooks/use-discovery";
import type {
  DiscoveryDiff,
  DiscoveryDiffHost,
  DiscoveryCompareDiff,
} from "../api/hooks/use-discovery";
import { StatusBadge, Skeleton, PaginationBar } from "../components";
import { jobStatus } from "../lib/job-status";
import { TableMessage } from "../components/data-table";
import { CreateDiscoveryModal } from "../components/create-discovery-modal";
import { DiscoveryJobError } from "../components/discovery-job-error";
import {
  DiscoveryRemoteNote,
  REMOTE_DISCOVERY_HINT,
} from "../components/discovery-remote-note";
import {
  DiscoveryUnprivilegedNote,
  REMOTE_UNPRIVILEGED_DISCOVERY_HINT,
  UNPRIVILEGED_DISCOVERY_HINT,
} from "../components/discovery-unprivileged-note";
import { useCan } from "../lib/permissions";
import { formatRelativeTime, shownPageCount } from "../lib/utils";
import { usePageClamp } from "../hooks/use-page-clamp";
import { useTableKeyNav } from "../hooks/use-table-key-nav";
import { hostDisplayName } from "../lib/identity-sources";
import { tableStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";
import type { HandlersDiscoveryResponse } from "../api/generated";

type DiscoveryJobResponse = HandlersDiscoveryResponse;

// ── Skeleton rows ─────────────────────────────────────────────────────────────

function SkeletonRows({ count }: { count: number }) {
  return (
    <>
      {Array.from({ length: count }).map((_, i) => (
        <tr key={i} className="border-b border-border/50">
          <td className="py-3 px-4 pr-4">
            <Skeleton className="h-3 w-32" />
          </td>
          <td className="py-3 pr-4">
            <Skeleton className="h-3 w-28" />
          </td>
          <td className="py-3 pr-4">
            <Skeleton className="h-3 w-12" />
          </td>
          <td className="py-3 pr-4">
            <Skeleton className="h-3 w-16" />
          </td>
          <td className="py-3 pr-4">
            <Skeleton className="h-1 w-20" />
          </td>
          <td className="py-3 pr-4">
            <Skeleton className="h-3 w-16" />
          </td>
          <td className="py-3 pr-4">
            <Skeleton className="h-3 w-16" />
          </td>
          <td className="py-3" />
        </tr>
      ))}
    </>
  );
}

// ── Changes tab components ────────────────────────────────────────────────────

function DiffHostRow({
  host,
  showStatusChange,
}: {
  host: DiscoveryDiffHost;
  showStatusChange?: boolean;
}) {
  return (
    <div className="flex items-center gap-3 text-xs py-1.5">
      <span className="font-mono text-text-secondary w-28 shrink-0">
        {host.ip_address}
      </span>
      <span className="text-text-muted w-20 shrink-0 truncate">
        {hostDisplayName(host) ?? "—"}
      </span>
      <span className="text-text-muted flex-1 truncate">
        {host.vendor ?? "—"}
      </span>
      {showStatusChange && host.previous_status && (
        <span className="text-text-muted shrink-0">
          {host.previous_status} → {host.status}
        </span>
      )}
      <span className="text-text-muted shrink-0">
        {formatRelativeTime(host.last_seen)}
      </span>
    </div>
  );
}

interface DiffSectionProps {
  title: string;
  count: number;
  hosts: DiscoveryDiffHost[];
  headerClass: string;
  showStatusChange?: boolean;
}

function DiffSection({
  title,
  count,
  hosts,
  headerClass,
  showStatusChange,
}: DiffSectionProps) {
  return (
    <section>
      <h4 className={cn("text-xs font-medium mb-2", headerClass)}>
        {title} ({count})
      </h4>
      {hosts.length === 0 ? (
        <p className="text-xs text-text-muted">None</p>
      ) : (
        <div className="space-y-0.5">
          {hosts.map((host) => (
            <DiffHostRow
              key={host.id}
              host={host}
              showStatusChange={showStatusChange}
            />
          ))}
        </div>
      )}
    </section>
  );
}

interface ChangesTabProps {
  diff?: DiscoveryDiff;
  isLoading: boolean;
  isError: boolean;
}

function ChangesTab({ diff, isLoading, isError }: ChangesTabProps) {
  if (isLoading) {
    return (
      <div className="space-y-2">
        {Array.from({ length: 5 }).map((_, i) => (
          <Skeleton key={i} className="h-8 w-full" />
        ))}
      </div>
    );
  }

  if (isError) {
    return <p className="text-xs text-danger">Failed to load changes.</p>;
  }

  if (!diff) return null;

  const isEmpty =
    diff.new_hosts.length === 0 &&
    diff.gone_hosts.length === 0 &&
    diff.changed_hosts.length === 0 &&
    diff.unchanged_count === 0;

  if (isEmpty) {
    return (
      <p className="text-xs text-text-muted">
        No changes detected in this run.
      </p>
    );
  }

  return (
    <div className="space-y-4">
      <DiffSection
        title="New"
        count={diff.new_hosts.length}
        hosts={diff.new_hosts}
        headerClass="text-success"
      />
      <DiffSection
        title="Gone"
        count={diff.gone_hosts.length}
        hosts={diff.gone_hosts}
        headerClass="text-danger"
      />
      <DiffSection
        title="Changed"
        count={diff.changed_hosts.length}
        hosts={diff.changed_hosts}
        headerClass="text-warning"
        showStatusChange
      />
      <section>
        <h4 className="text-xs font-medium text-text-muted mb-2">Unchanged</h4>
        <p className="text-xs text-text-muted">
          {diff.unchanged_count} hosts unchanged
        </p>
      </section>
    </div>
  );
}

// ── Detail panel ──────────────────────────────────────────────────────────────

type DetailTab = "overview" | "changes";

interface DetailPanelProps {
  job: DiscoveryJobResponse;
  onClose: () => void;
  initialTab?: DetailTab;
}

function MetaRow({ label, value }: { label: string; value?: React.ReactNode }) {
  if (value === undefined || value === null || value === "") return null;
  return (
    <div className="flex gap-3 text-xs">
      <span className="text-text-muted w-24 shrink-0">{label}</span>
      <span className="text-text-secondary break-all">{value}</span>
    </div>
  );
}

function DiscoveryDetailPanel({
  job,
  onClose,
  initialTab = "overview",
}: DetailPanelProps) {
  const title = job.name || `Discovery #${job.id}`;
  const isCompleted = job.status === "completed";
  // Only a completed run has changes to show.
  const [tab, setTab] = useState<DetailTab>(
    isCompleted ? initialTab : "overview",
  );

  const {
    data: diff,
    isLoading: diffLoading,
    isError: diffError,
  } = useDiscoveryDiff(job.id ?? "", isCompleted);

  return (
    // The page has one table; a job can be opened from Networks, with no row here.
    <DetailDrawer label="Discovery job details" onClose={onClose} returnFocusTo="[data-table-nav]">
        {/* Header */}
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-sm font-medium text-text-primary truncate">
              {title}
            </p>
            <p className="text-xs font-mono text-text-secondary">
              {job.networks?.join(", ") ?? "—"}
            </p>
            <StatusBadge status={jobStatus(job)} />
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close panel"
            className="shrink-0 p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Tab bar */}
        <div className="border-b border-border px-5 shrink-0 flex gap-4">
          <button
            type="button"
            onClick={() => setTab("overview")}
            className={cn(
              "text-xs py-2 border-b-2 -mb-px transition-colors",
              tab === "overview"
                ? "border-accent text-text-primary font-medium"
                : "border-transparent text-text-muted hover:text-text-secondary",
            )}
          >
            Overview
          </button>
          <button
            type="button"
            onClick={() => isCompleted && setTab("changes")}
            disabled={!isCompleted}
            className={cn(
              "text-xs py-2 border-b-2 -mb-px transition-colors",
              tab === "changes"
                ? "border-accent text-text-primary font-medium"
                : "border-transparent text-text-muted",
              !isCompleted && "opacity-40 cursor-not-allowed",
            )}
          >
            Changes
          </button>
        </div>

        {/* Scrollable body */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-6">
          {tab === "overview" ? (
            <>
              {/* Progress (only when running) */}
              {job.status === "running" && (
                <section>
                  <h3 className="text-xs font-medium text-text-primary mb-3">
                    Progress
                  </h3>
                  <div className="space-y-1.5">
                    <div className="w-full bg-border rounded-full h-1">
                      <div
                        className="bg-accent h-1 rounded-full"
                        style={{ width: `${job.progress ?? 0}%` }}
                      />
                    </div>
                    <p className="text-xs text-text-muted">
                      {job.progress ?? 0}%
                    </p>
                  </div>
                </section>
              )}

              {/* Why a failed job ended */}
              {job.last_error && !job.stopped && (
                <section>
                  <h3 className="text-xs font-medium text-text-primary mb-2">
                    Error
                  </h3>
                  <p role="alert" className="text-xs text-danger break-words">
                    {job.last_error}
                  </p>
                </section>
              )}

              {/* Details */}
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3">
                  Details
                </h3>
                <div className="space-y-2">
                  <MetaRow label="ID" value={job.id} />
                  <MetaRow label="Network" value={job.networks?.join(", ")} />
                  <MetaRow
                    label="Method"
                    value={
                      job.method
                        ? (DISCOVERY_METHOD_LABELS[job.method] ?? job.method)
                        : undefined
                    }
                  />
                  <MetaRow label="Status" value={jobStatus(job)} />
                  {job.remote && (
                    <MetaRow label="Run by" value={REMOTE_DISCOVERY_HINT} />
                  )}
                  {job.unprivileged && (
                    <MetaRow
                      label="Probes"
                      value={
                        job.remote
                          ? REMOTE_UNPRIVILEGED_DISCOVERY_HINT
                          : UNPRIVILEGED_DISCOVERY_HINT
                      }
                    />
                  )}
                </div>
              </section>

              {/* Timestamps */}
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3">
                  Timestamps
                </h3>
                <div className="space-y-2">
                  <MetaRow
                    label="Started"
                    value={
                      job.started_at
                        ? formatRelativeTime(job.started_at)
                        : undefined
                    }
                  />
                  <MetaRow
                    label="Created"
                    value={
                      job.created_at
                        ? formatRelativeTime(job.created_at)
                        : undefined
                    }
                  />
                </div>
              </section>
            </>
          ) : (
            <ChangesTab
              diff={diff}
              isLoading={diffLoading}
              isError={diffError}
            />
          )}
        </div>
    </DetailDrawer>
  );
}

// ── Compare panel ─────────────────────────────────────────────────────────────

interface ComparePanelProps {
  jobs: DiscoveryJobResponse[];
  runA: string;
  runB: string;
  onRunAChange: (id: string) => void;
  onRunBChange: (id: string) => void;
  result: DiscoveryCompareDiff | undefined;
  isLoading: boolean;
  error: unknown;
  onClose: () => void;
}

/** Identifies the network(s) a run scanned, so runs can be matched. */
function networkKey(j: DiscoveryJobResponse): string {
  return [...(j.networks ?? [])].sort().join(",");
}

function ComparePanel({
  jobs,
  runA,
  runB,
  onRunAChange,
  onRunBChange,
  result,
  isLoading,
  error,
  onClose,
}: ComparePanelProps) {
  const completedJobs = jobs.filter((j) => j.status === "completed");

  const options = completedJobs.map((j) => {
    const timestamp = j.started_at || j.created_at;
    const label = [
      j.name?.trim(),
      j.networks?.join(", "),
      j.method && (DISCOVERY_METHOD_LABELS[j.method] ?? j.method),
      timestamp && new Date(timestamp).toLocaleString(),
    ].filter(Boolean).join(" · ");
    return { id: j.id ?? "", label, networkKey: networkKey(j) };
  });
  // A run with no recorded network is unknown: it neither restricts nor is restricted.
  const baselineKey = options.find((o) => o.id === runA)?.networkKey || undefined;
  const counts = new Map<string, number>();
  for (const { label } of options) counts.set(label, (counts.get(label) ?? 0) + 1);
  const renderOptions = (restrictToBaseline: boolean) =>
    options.map(({ id, label, networkKey: key }) => {
      const otherNetwork =
        restrictToBaseline && baselineKey !== undefined && key !== "" && key !== baselineKey;
      return (
        <option
          key={id}
          value={id}
          disabled={otherNetwork}
          title={
            otherNetwork
              ? "Different network from the baseline run; only runs of the same network can be compared"
              : undefined
          }
        >
          {!label ? id : counts.get(label) === 1 ? label : label + " · " + id.slice(0, 8)}
        </option>
      );
    });

  return (
    <div className="bg-surface border border-border rounded-lg p-4 space-y-4">
      {/* Header */}
      <div className="flex items-center justify-between">
        <h3 className="text-sm font-medium text-text-primary">
          Compare Discovery Runs
        </h3>
        <button
          type="button"
          onClick={onClose}
          aria-label="Close compare panel"
          className="text-text-muted hover:text-text-primary transition-colors"
        >
          <X className="h-4 w-4" />
        </button>
      </div>

      {/* Run selectors */}
      <div className="flex items-center gap-3 flex-wrap">
        <div className="flex flex-col gap-1 flex-1 min-w-36">
          <label className="text-xs text-text-muted">Baseline (A)</label>
          <select
            value={runA}
            onChange={(e) => {
              const next = e.target.value;
              onRunAChange(next);
              // Drop a current run that is on another network than the new baseline.
              const nextKey = options.find((o) => o.id === next)?.networkKey;
              const bKey = options.find((o) => o.id === runB)?.networkKey;
              if (nextKey && bKey && nextKey !== bKey) {
                onRunBChange("");
              }
            }}
            aria-label="Baseline run A"
            className="bg-surface-raised border border-border rounded px-2 py-1.5 text-xs text-text-secondary focus:outline-none focus:border-accent"
          >
            <option value="">Select a run…</option>
            {renderOptions(false)}
          </select>
        </div>

        <ArrowRight className="h-4 w-4 text-text-muted shrink-0 mt-4" />

        <div className="flex flex-col gap-1 flex-1 min-w-36">
          <label className="text-xs text-text-muted">Current (B)</label>
          <select
            value={runB}
            onChange={(e) => onRunBChange(e.target.value)}
            aria-label="Current run B"
            className="bg-surface-raised border border-border rounded px-2 py-1.5 text-xs text-text-secondary focus:outline-none focus:border-accent"
          >
            <option value="">Select a run…</option>
            {renderOptions(true)}
          </select>
          {baselineKey !== undefined && (
            <p className="text-[11px] text-text-muted">
              Only runs of the baseline&apos;s network can be selected.
            </p>
          )}
        </div>
      </div>

      {/* Results */}
      {isLoading && (
        <p className="text-xs text-text-muted">Loading comparison…</p>
      )}
      {!!error && !isLoading && (
        <p className="text-xs text-danger">
          {error instanceof Error ? error.message : "Failed to compare runs."}
        </p>
      )}
      {result && !isLoading && (
        <div className="space-y-3">
          {/* Summary counts */}
          <div className="flex items-center gap-4 text-xs flex-wrap">
            <span className="text-success">
              ● {result.new_hosts.length} new
            </span>
            <span className="text-danger">
              ● {result.gone_hosts.length} gone
            </span>
            <span
              className={
                result.changed_hosts.length > 0
                  ? "text-warning"
                  : "text-text-muted"
              }
            >
              ○ {result.changed_hosts.length} changed
            </span>
            <span className="text-text-muted">
              {result.unchanged_count} unchanged
            </span>
          </div>

          {/* Diff sections */}
          {result.new_hosts.length > 0 && (
            <DiffSection
              title="New"
              count={result.new_hosts.length}
              hosts={result.new_hosts}
              headerClass="text-success"
            />
          )}
          {result.gone_hosts.length > 0 && (
            <DiffSection
              title="Gone"
              count={result.gone_hosts.length}
              hosts={result.gone_hosts}
              headerClass="text-danger"
            />
          )}
          {result.changed_hosts.length > 0 && (
            <DiffSection
              title="Changed"
              count={result.changed_hosts.length}
              hosts={result.changed_hosts}
              headerClass="text-warning"
              showStatusChange
            />
          )}
          {result.new_hosts.length === 0 &&
            result.gone_hosts.length === 0 &&
            result.changed_hosts.length === 0 && (
              <p className="text-xs text-text-muted">
                No differences between these two runs.
              </p>
            )}
        </div>
      )}
    </div>
  );
}

// ── Page ──────────────────────────────────────────────────────────────────────

export function DiscoveryPage() {
  // The open job lives in the URL, so a link to a job, such as the "Discovery
  // completed" toast, also opens it while this page is already showing.
  const search = useSearch({ from: "/discovery" });
  const navigate = useNavigate({ from: "/discovery" });
  const selectedJobId = search.job ?? null;
  const openJob = (job?: string) =>
    void navigate({ to: "/discovery", search: { job }, resetScroll: false });

  const { page, pageSize, setPage, barProps } = usePagination();
  const [showCreate, setShowCreate] = useState(false);

  // Compare state
  const [showCompare, setShowCompare] = useState(false);
  const [compareRunA, setCompareRunA] = useState("");
  const [compareRunB, setCompareRunB] = useState("");

  const queryParams = { page, page_size: pageSize };
  const { data, isLoading, isFetching, isError } = useDiscoveryJobs(queryParams);
  usePageClamp(page, setPage, { data, isFetching });

  const jobs = data?.data ?? [];
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 1;
  const shownPages = shownPageCount(page, totalPages, isError);

  const { mutate: startDiscovery } = useStartDiscovery();
  const { mutate: stopDiscovery } = useStopDiscovery();
  // Create, start and stop all POST below /discovery.
  const canWriteDiscovery = useCan("POST", "/discovery");
  const { toast } = useToast();
  // The API's 400 and 409 messages say why a start or stop was refused.
  const onActionError = {
    onError: (err: Error) => toast.error(err.message),
  };

  // A job linked via ?job= may be older than the loaded page; fetch it by id.
  const jobInPage = selectedJobId
    ? jobs.find((j) => j.id === selectedJobId)
    : undefined;
  const { data: fetchedJob } = useDiscoveryJob(
    selectedJobId && !jobInPage && !isLoading ? selectedJobId : "",
  );
  const selectedJob = selectedJobId
    ? (jobInPage ?? (fetchedJob?.id === selectedJobId ? fetchedJob : null))
    : null;

  const compareEnabled = showCompare && !!compareRunA && !!compareRunB;
  const {
    data: compareResult,
    isLoading: compareLoading,
    error: compareError,
  } = useDiscoveryCompare(compareRunA, compareRunB, compareEnabled);

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: jobs,
    onActivate: (job) => openJob(job.id),
  });

  return (
    <>
      <div className="space-y-4">
        {/* Toolbar */}
        <div className="flex items-center justify-end gap-2">
          <Button
            variant="secondary"
            onClick={() => setShowCompare((v) => !v)}
            icon={<GitCompare className="h-3.5 w-3.5" />}
          >
            Compare runs
          </Button>
          {canWriteDiscovery && (
            <Button
              onClick={() => setShowCreate(true)}
              icon={<Plus className="h-3.5 w-3.5" />}
            >
              New discovery job
            </Button>
          )}
        </div>

        {/* Compare panel */}
        {showCompare && (
          <ComparePanel
            jobs={jobs}
            runA={compareRunA}
            runB={compareRunB}
            onRunAChange={setCompareRunA}
            onRunBChange={setCompareRunB}
            result={compareResult}
            isLoading={compareLoading}
            error={compareError}
            onClose={() => {
              setShowCompare(false);
              setCompareRunA("");
              setCompareRunB("");
            }}
          />
        )}

        {/* Table card */}
        <div className="bg-surface rounded-lg border border-border overflow-hidden">
          <div
            {...containerProps}
            aria-label="Discovery jobs table"
            className={cn("overflow-x-auto", tableStyles.region)}
          >
            <table className="w-full text-xs">
              <thead>
                <tr className="border-b border-border bg-surface">
                  <th className="text-left font-medium text-text-muted px-4 py-3 pr-4">
                    Name / Network
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Method
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Status
                  </th>
                  <th className="text-right font-medium text-text-muted py-3 pr-4 whitespace-nowrap">
                    Hosts found
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Progress
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Started
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Created
                  </th>
                  <th className="py-3" />
                </tr>
              </thead>
              <tbody>
                {isLoading ? (
                  <SkeletonRows count={5} />
                ) : isError && jobs.length === 0 ? (
                  <TableMessage colSpan={8} tone="danger">
                    Failed to load discovery jobs.
                  </TableMessage>
                ) : jobs.length === 0 ? (
                  <tr>
                    <td
                      colSpan={8}
                      className="py-10 text-center text-xs text-text-muted"
                    >
                      No discovery jobs found.
                    </td>
                  </tr>
                ) : (
                  jobs.map((job, idx) => (
                    <tr
                      key={job.id}
                      {...rowProps(idx)}
                      onClick={() => {
                        openJob(job.id);
                        setFocusedIndex(idx);
                      }}
                      className={cn(
                        "border-b border-border/50 last:border-0",
                        "hover:bg-surface-raised/50 transition-colors cursor-pointer",
                        isFocused(idx) && tableStyles.rowFocused,
                      )}
                    >
                      <td className="py-3 px-4 pr-4 text-text-secondary">
                        {job.name?.trim() && <div>{job.name}</div>}
                        <div className="font-mono text-text-muted">
                          {job.networks?.join(", ") || (job.name?.trim() ? null : "—")}
                        </div>
                      </td>
                      <td className="py-3 pr-4 text-text-secondary">
                        {job.method
                          ? (DISCOVERY_METHOD_LABELS[job.method] ?? job.method)
                          : "—"}
                        <DiscoveryRemoteNote
                          remote={job.remote}
                          className="block mt-1"
                        />
                        <DiscoveryUnprivilegedNote
                          unprivileged={job.unprivileged}
                          remote={job.remote}
                          className="block mt-1"
                        />
                      </td>
                      <td className="py-3 pr-4">
                        <StatusBadge status={jobStatus(job)} />
                        <DiscoveryJobError
                          error={job.stopped ? undefined : job.last_error}
                          className="mt-1"
                        />
                      </td>
                      <td className="py-3 pr-4 text-right tabular-nums text-text-secondary">
                        {job.hosts_found ?? "—"}
                      </td>
                      <td className="py-3 pr-4">
                        {job.status === "running" ? (
                          <div className="w-full bg-border rounded-full h-1 min-w-16">
                            <div
                              className="bg-accent h-1 rounded-full"
                              style={{ width: `${job.progress ?? 0}%` }}
                            />
                          </div>
                        ) : (
                          <span className="text-text-muted">—</span>
                        )}
                      </td>
                      <td className="py-3 pr-4 text-text-muted whitespace-nowrap">
                        {job.started_at
                          ? formatRelativeTime(job.started_at)
                          : "—"}
                      </td>
                      <td className="py-3 pr-4 text-text-muted whitespace-nowrap">
                        {job.created_at
                          ? formatRelativeTime(job.created_at)
                          : "—"}
                      </td>
                      <td
                        className="py-3 pr-4"
                        onClick={(e) => e.stopPropagation()}
                      >
                        {canWriteDiscovery && job.status === "pending" && (
                          <Button
                            variant="secondary"
                            size="sm"
                            onClick={() =>
                              startDiscovery(job.id ?? "", onActionError)
                            }
                          >
                            ▶ Start
                          </Button>
                        )}
                        {canWriteDiscovery && job.status === "running" && (
                          <Button
                            variant="danger"
                            size="sm"
                            onClick={() =>
                              stopDiscovery(job.id ?? "", onActionError)
                            }
                          >
                            ■ Stop
                          </Button>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>

          {/* Pagination */}
          {!isLoading && showPagination(shownPages, pagination?.total_items ?? jobs.length) && (
            <div className="px-4 pb-3">
              <PaginationBar {...barProps} totalPages={shownPages} />
            </div>
          )}
        </div>
      </div>

      {/* Detail panel */}
      {selectedJob && (
        <DiscoveryDetailPanel
          key={selectedJob.id}
          job={selectedJob}
          onClose={() => openJob(undefined)}
          initialTab={search.tab}
        />
      )}

      {/* Create modal */}
      {showCreate && (
        <CreateDiscoveryModal onClose={() => setShowCreate(false)} />
      )}
    </>
  );
}
