import { useState } from "react";
import { X, Plus, ArrowRight, GitCompare } from "lucide-react";
import { Link, useSearch } from "@tanstack/react-router";
import { isConflict, isNotFound } from "../api/errors";
import { useToast } from "../components/toast-provider";
import { DISCOVERY_METHOD_LABELS } from "../lib/discovery-methods";
import { Button } from "../components/button";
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
  DeviceSuggestion,
} from "../api/hooks/use-discovery";
import {
  useAcceptSuggestion,
  useDismissSuggestion,
} from "../api/hooks/use-devices";
import { StatusBadge, Skeleton, PaginationBar } from "../components";
import { CreateDiscoveryModal } from "../components/create-discovery-modal";
import { DiscoveryJobError } from "../components/discovery-job-error";
import {
  DiscoveryUnprivilegedNote,
  UNPRIVILEGED_DISCOVERY_HINT,
} from "../components/discovery-unprivileged-note";
import { useCan } from "../lib/permissions";
import { formatRelativeTime } from "../lib/utils";
import { cn } from "../lib/utils";
import type { components } from "../api/types";

type DiscoveryJobResponse = components["schemas"]["handlers.DiscoveryResponse"];

const PAGE_SIZE = 20;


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
        {host.hostname ?? "—"}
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

// ── Suggestion cards ──────────────────────────────────────────────────────────

function confidenceBadgeClass(score: number): string {
  if (score >= 70) return "bg-success/10 text-success border border-success/20";
  if (score >= 40) return "bg-warning/10 text-warning border border-warning/20";
  return "bg-danger/10 text-danger border border-danger/20";
}

function SuggestionCard({ suggestion, host, canDecide }: {
  canDecide: boolean;
  suggestion: DeviceSuggestion;
  host?: DiscoveryDiffHost;
}) {
  const { toast } = useToast();
  const { mutateAsync: accept, isPending: isAccepting } = useAcceptSuggestion();
  const { mutateAsync: dismiss, isPending: isDismissing } = useDismissSuggestion();

  async function review(action: "link" | "separate") {
    try {
      const decide = action === "link" ? accept : dismiss;
      await decide(suggestion.id);
    } catch (error) {
      if (isNotFound(error)) {
        toast.error("This suggestion has changed or was already reviewed.");
      } else if (isConflict(error)) {
        toast.error("The host link or review decision has changed. Check the latest details.");
      } else {
        toast.error(action === "link" ? "Failed to merge the host with the device." : "Failed to keep the host separate.");
      }
    }
  }

  return (
    <div
      className="bg-surface rounded border border-border p-3 text-xs space-y-2"
      data-testid="suggestion-card"
    >
      <div className="flex items-start justify-between gap-2">
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 min-w-0">
          <dt className="text-text-muted">Host</dt>
          <dd className="break-all">
            <span className="font-mono">{host?.ip_address || suggestion.host_id}</span>
            {host?.hostname && <span className="ml-2 text-text-secondary">{host.hostname}</span>}
          </dd>
          <dt className="text-text-muted">Device</dt>
          <dd className="break-all">
            <Link to="/devices/$id" params={{ id: suggestion.device_id }}
              className="font-medium text-accent hover:underline">
              {suggestion.device_name || suggestion.device_id}
            </Link>
            {suggestion.device_name && (
              <span className="ml-2 font-mono text-text-muted" title={suggestion.device_id}>
                {suggestion.device_id.slice(0, 8)}
              </span>
            )}
          </dd>
        </dl>
        <span
          className={`inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium ${confidenceBadgeClass(suggestion.confidence_score)}`}
        >
          {suggestion.confidence_score}%
        </span>
      </div>
      {suggestion.confidence_reason && (
        <p className="text-text-muted break-words">{suggestion.confidence_reason}</p>
      )}
      {canDecide && (
        <div className="flex flex-wrap gap-1.5">
          <Button
            size="sm"
            onClick={() => void review("link")}
            loading={isAccepting}
            disabled={isDismissing}
          >
            Merge
          </Button>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void review("separate")}
            loading={isDismissing}
            disabled={isAccepting}
          >
            Keep separate
          </Button>
        </div>
      )}
    </div>
  );
}

interface ChangesTabProps {
  diff?: DiscoveryDiff;
  isLoading: boolean;
  isError: boolean;
}

function ChangesTab({ diff, isLoading, isError }: ChangesTabProps) {
  // Both decisions require host write access, even for users who can run discovery.
  const canDecide = useCan("POST", "/devices/suggestions/x/accept");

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
        No changes recorded for this run. Older runs may have incomplete records.
      </p>
    );
  }

  return (
    <div className="space-y-4">
      <p className="text-xs text-text-muted">
        New and Changed show only events recorded by this run. Older runs may have incomplete records.
      </p>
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
        <h4 className="text-xs font-medium text-text-muted mb-2">Other hosts in this network</h4>
        <p className="text-xs text-text-muted">
          {diff.unchanged_count} {diff.unchanged_count === 1 ? "host" : "hosts"} without a recorded change
        </p>
      </section>

      {(() => {
        const activeSuggestions = (diff.suggestions ?? []).filter((s) => !s.dismissed);
        if (activeSuggestions.length === 0) return null;
        const hosts = new Map([...diff.new_hosts, ...diff.changed_hosts].map((host) => [host.id, host]));
        return (
          <section data-testid="suggestions-section">
            <h4 className="text-xs font-medium text-warning mb-2">
              Device Suggestions ({activeSuggestions.length})
            </h4>
            {canDecide && (
              <p className="mb-2 text-xs text-text-muted">
                Merge links the host to the device and preserves its address, history and settings.
                Keep separate leaves the host unlinked and hides this match until the reason for it changes.
              </p>
            )}
            <div className="space-y-2">
              {activeSuggestions.map((s) => (
                <SuggestionCard key={s.id} suggestion={s} host={hosts.get(s.host_id)} canDecide={canDecide} />
              ))}
            </div>
          </section>
        );
      })()}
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
        aria-label="Discovery job details"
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
            <p className="text-sm font-medium text-text-primary truncate">
              {title}
            </p>
            <p className="text-xs font-mono text-text-secondary">
              {job.networks?.join(", ") ?? "—"}
            </p>
            <StatusBadge status={job.status ?? "unknown"} />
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
              {job.last_error && (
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
                  <MetaRow label="Status" value={job.status} />
                  {job.unprivileged && (
                    <MetaRow label="Probes" value={UNPRIVILEGED_DISCOVERY_HINT} />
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
      </div>
    </>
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
  const search = useSearch({ from: "/discovery" });

  const [page, setPage] = useState(1);
  const [selectedJobId, setSelectedJobId] = useState<string | null>(
    search.job ?? null,
  );
  const [showCreate, setShowCreate] = useState(false);

  // Compare state
  const [showCompare, setShowCompare] = useState(false);
  const [compareRunA, setCompareRunA] = useState("");
  const [compareRunB, setCompareRunB] = useState("");

  const queryParams = { page, page_size: PAGE_SIZE };
  const { data, isLoading } = useDiscoveryJobs(queryParams);

  const jobs = data?.data ?? [];
  const pagination = data?.pagination;
  const totalPages = pagination?.total_pages ?? 1;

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
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead>
                <tr className="border-b border-border bg-surface">
                  <th className="text-left font-medium text-text-muted px-4 py-3 pr-4">
                    Name
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Network
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Method
                  </th>
                  <th className="text-left font-medium text-text-muted py-3 pr-4">
                    Status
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
                  jobs.map((job) => (
                    <tr
                      key={job.id}
                      onClick={() => setSelectedJobId(job.id ?? null)}
                      className={cn(
                        "border-b border-border/50 last:border-0",
                        "hover:bg-surface-raised/50 transition-colors cursor-pointer",
                      )}
                    >
                      <td className="py-3 px-4 pr-4 text-text-secondary">
                        {job.name ?? "—"}
                      </td>
                      <td className="py-3 pr-4 font-mono text-text-secondary">
                        {job.networks?.join(", ") ?? "—"}
                      </td>
                      <td className="py-3 pr-4 text-text-secondary">
                        {job.method
                          ? (DISCOVERY_METHOD_LABELS[job.method] ?? job.method)
                          : "—"}
                        <DiscoveryUnprivilegedNote
                          unprivileged={job.unprivileged}
                          className="block mt-1"
                        />
                      </td>
                      <td className="py-3 pr-4">
                        <StatusBadge status={job.status ?? "unknown"} />
                        <DiscoveryJobError
                          error={job.last_error}
                          className="mt-1"
                        />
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
          {!isLoading && jobs.length > 0 && totalPages > 1 && (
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
      </div>

      {/* Detail panel */}
      {selectedJob && (
        <DiscoveryDetailPanel
          job={selectedJob}
          onClose={() => setSelectedJobId(null)}
          initialTab={selectedJobId === search.job ? search.tab : undefined}
        />
      )}

      {/* Create modal */}
      {showCreate && (
        <CreateDiscoveryModal onClose={() => setShowCreate(false)} />
      )}
    </>
  );
}
