import { useClientPagination } from "../../hooks/use-pagination";
import { Activity } from "lucide-react";
import { useWorkers } from "../../api/hooks/use-system";
import { StatusBadge, PaginationBar, Skeleton } from "../../components";
import { formatJobDuration, formatRelativeTime } from "../../lib/utils";

// ── Section 2 — Workers table ──────────────────────────────────────────────────

interface WorkerInfo {
  id: string;
  status: string;
  current_job?: {
    type?: string;
    target?: string;
    start_time?: string;
  } | null;
}

function workerTaskDescription(worker: WorkerInfo): string {
  if (worker.current_job) {
    const { type, target } = worker.current_job;
    if (type && target) return `${type}: ${target}`;
    if (type) return type;
  }
  return worker.status === "idle" ? "Idle" : "—";
}

export function WorkersCard() {
  const { data: workersRaw, isLoading, isError } = useWorkers();

  // The endpoint isn't in the generated types yet; handle shape at runtime.
  const payload = workersRaw as Record<string, unknown> | undefined;
  const workers: WorkerInfo[] = Array.isArray(payload?.workers)
    ? (payload!.workers as WorkerInfo[])
    : Array.isArray(payload?.data)
      ? (payload!.data as WorkerInfo[])
      : [];
  const avgJobDuration =
    typeof payload?.avg_job_duration === "number"
      ? payload.avg_job_duration
      : 0;
  const queueSize = payload?.queue_size;
  const { rows, pagination } = useClientPagination(workers);

  return (
    <div className="bg-surface rounded-lg border border-border overflow-hidden">
      {/* Card header */}
      <div className="px-4 py-3 border-b border-border flex items-center gap-2">
        <Activity className="h-4 w-4 text-text-muted" />
        <span className="text-xs font-medium text-text-primary">Workers</span>
        {!isLoading && (workers.length > 0 || typeof queueSize === "number") && (
          <span className="ml-auto text-[10px] text-text-muted">
            {workers.length} worker{workers.length !== 1 ? "s" : ""}
            {typeof queueSize === "number" && ` · ${queueSize} queued`}
            {avgJobDuration > 0 &&
              ` · avg job ${formatJobDuration(avgJobDuration)}`}
          </span>
        )}
      </div>

      {/* Table */}
      <div className="overflow-x-auto">
        <table className="w-full text-xs">
          <thead>
            <tr className="border-b border-border">
              {["ID", "Status", "Task", "Task started"].map((col) => (
                <th
                  key={col}
                  className="text-left px-4 py-2 text-[10px] uppercase tracking-wide text-text-muted font-medium"
                >
                  {col}
                </th>
              ))}
            </tr>
          </thead>

          <tbody>
            {/* Loading skeleton */}
            {isLoading &&
              Array.from({ length: 3 }).map((_, i) => (
                <tr key={i} className="border-b border-border last:border-0">
                  <td className="px-4 py-3">
                    <Skeleton className="h-3 w-20" />
                  </td>
                  <td className="px-4 py-3">
                    <Skeleton className="h-3 w-14" />
                  </td>
                  <td className="px-4 py-3">
                    <Skeleton className="h-3 w-32" />
                  </td>
                  <td className="px-4 py-3">
                    <Skeleton className="h-3 w-16" />
                  </td>
                </tr>
              ))}

            {/* Workers rows */}
            {!isLoading &&
              rows.map((worker) => (
                <tr
                  key={worker.id}
                  className="border-b border-border last:border-0 hover:bg-surface-raised/50 transition-colors"
                >
                  <td className="px-4 py-3 font-mono text-text-secondary">
                    <span title={worker.id}>
                      {worker.id.length > 12
                        ? `${worker.id.slice(0, 12)}…`
                        : worker.id}
                    </span>
                  </td>
                  <td className="px-4 py-3">
                    <StatusBadge status={worker.status} />
                  </td>
                  <td className="px-4 py-3 text-text-secondary">
                    {workerTaskDescription(worker)}
                  </td>
                  <td className="px-4 py-3 text-text-muted whitespace-nowrap">
                    {worker.status !== "idle" && worker.current_job?.start_time
                      ? formatRelativeTime(worker.current_job.start_time)
                      : "—"}
                  </td>
                </tr>
              ))}

            {/* Empty state */}
            {!isLoading && workers.length === 0 && (
              <tr>
                <td
                  colSpan={4}
                  className={`px-4 py-8 text-center ${isError ? "text-danger" : "text-text-muted"}`}
                >
                  {isError ? "Failed to load workers." : "No workers running"}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {pagination && <PaginationBar {...pagination} />}
    </div>
  );
}
