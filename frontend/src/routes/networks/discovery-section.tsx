import { useState } from "react";
import { Plus, RefreshCw, ScanSearch } from "lucide-react";
import { Button } from "../../components/button";
import {
  useDiscoveryJobs,
  useStartDiscovery,
  useStopDiscovery,
  useRerunDiscovery,
} from "../../api/hooks/use-discovery";
import { PaginationBar, StatusBadge } from "../../components";
import { jobStatus } from "../../lib/job-status";
import { TableMessage } from "../../components/data-table";
import { CreateDiscoveryModal } from "../../components/create-discovery-modal";
import { DiscoveryJobError } from "../../components/discovery-job-error";
import { DiscoveryRemoteNote } from "../../components/discovery-remote-note";
import { DiscoveryUnprivilegedNote } from "../../components/discovery-unprivileged-note";
import { useToast } from "../../components/toast-provider";
import { useCan } from "../../lib/permissions";
import { formatRelativeTime, shownPageCount, cn } from "../../lib/utils";
import { usePageClamp } from "../../hooks/use-page-clamp";
import { useTableKeyNav } from "../../hooks/use-table-key-nav";
import { tableStyles } from "../../lib/table-styles";
import {
  DISCOVERY_METHOD_LABELS,
  DISCOVERY_PAGE_SIZE,
  type DiscoveryJobResponse,
} from "./constants";
import { DiscoveryJobDetailsButton } from "./discovery-job-details-button";
import { useOpenDiscoveryJob } from "./open-discovery-job";
import { DiscoverySkeletonRows } from "./shared";

// ── All-networks discovery jobs section ───────────────────────────────────────

export function DiscoverySection() {
  const openJob = useOpenDiscoveryJob();
  const [page, setPage] = useState(1);
  const [showCreate, setShowCreate] = useState(false);
  const { toast } = useToast();
  // Create, start, stop and rerun all POST below /discovery.
  const canWriteDiscovery = useCan("POST", "/discovery");

  const queryParams = { page, page_size: DISCOVERY_PAGE_SIZE };
  const { data, isLoading, isFetching, isError } = useDiscoveryJobs(queryParams);
  usePageClamp(page, setPage, { data, isFetching });

  const jobs = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 1;
  const shownPages = shownPageCount(page, totalPages, isError);

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: jobs,
    onActivate: (job) => openJob(job.id),
  });

  const { mutate: startDiscovery } = useStartDiscovery();
  const { mutate: stopDiscovery } = useStopDiscovery();
  const { mutate: rerunDiscovery, isPending: isRerunning } =
    useRerunDiscovery();
  // The API's 400 and 409 messages say why a start or stop was refused.
  const onActionError = {
    onError: (err: Error) => toast.error(err.message),
  };

  function handleRerun(job: DiscoveryJobResponse) {
    rerunDiscovery(
      {
        networks: job.networks ?? [],
        method: job.method ?? "tcp",
        name: job.name ?? undefined,
      },
      {
        onSuccess: () => toast.success("Discovery restarted"),
        onError: (err) =>
          toast.error(err instanceof Error ? err.message : "Failed to rerun"),
      },
    );
  }

  return (
    <>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 className="text-sm font-medium text-text-primary flex items-center gap-2">
            <ScanSearch className="h-4 w-4 text-text-muted" />
            Discovery Jobs
          </h2>
          <a href="#/discovery" className="mr-auto text-xs text-accent hover:underline">
            View history and compare runs
          </a>
          {canWriteDiscovery && (
            <Button
              onClick={() => setShowCreate(true)}
              variant="secondary"
              className="text-xs h-7 px-3"
            >
              <Plus className="h-3 w-3 mr-1" />
              New discovery job
            </Button>
          )}
        </div>

        <div className="bg-surface rounded-lg border border-border overflow-hidden">
          <div
            {...containerProps}
            aria-label="Discovery jobs table"
            className={cn("overflow-x-auto", tableStyles.region)}
          >
            <table className="w-full text-xs">
              <thead>
                <tr className="border-b border-border bg-surface-raised text-left">
                  <th className="font-medium text-text-muted px-4 py-2.5 pr-4 whitespace-nowrap">
                    Name / Network
                  </th>
                  <th className="font-medium text-text-muted py-2.5 pr-4 whitespace-nowrap">
                    Method
                  </th>
                  <th className="font-medium text-text-muted py-2.5 pr-4 whitespace-nowrap">
                    Status
                  </th>
                  <th className="font-medium text-text-muted py-2.5 pr-4 whitespace-nowrap text-right">
                    Hosts found
                  </th>
                  <th className="font-medium text-text-muted py-2.5 pr-4 whitespace-nowrap">
                    Progress
                  </th>
                  <th className="font-medium text-text-muted py-2.5 pr-4 whitespace-nowrap">
                    Started
                  </th>
                  <th className="font-medium text-text-muted py-2.5 pr-4 whitespace-nowrap">
                    Created
                  </th>
                  <th className="py-2.5" />
                </tr>
              </thead>
              <tbody>
                {isLoading ? (
                  <DiscoverySkeletonRows count={5} />
                ) : isError && jobs.length === 0 ? (
                  <TableMessage colSpan={8} tone="danger">
                    Failed to load discovery jobs.
                  </TableMessage>
                ) : jobs.length === 0 ? (
                  <tr>
                    <td
                      colSpan={8}
                      className="py-8 text-center text-xs text-text-muted"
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
                        "border-b border-border/50 last:border-0 cursor-pointer",
                        "hover:bg-surface-raised/50 transition-colors",
                        isFocused(idx) && tableStyles.rowFocused,
                      )}
                    >
                      <td className="py-2.5 px-4 pr-4">
                        <div className="text-text-secondary">
                          {job.name ?? "—"}
                        </div>
                        <div className="font-mono text-text-muted">
                          {job.networks?.join(", ") ?? "—"}
                        </div>
                      </td>
                      <td className="py-2.5 pr-4 text-text-secondary">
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
                      <td className="py-2.5 pr-4">
                        <StatusBadge status={jobStatus(job)} />
                        <DiscoveryJobError
                          error={job.stopped ? undefined : job.last_error}
                          className="mt-1"
                        />
                      </td>
                      <td className="py-2.5 pr-4 text-right tabular-nums text-text-secondary">
                        {job.hosts_found != null ? job.hosts_found : "—"}
                      </td>
                      <td className="py-2.5 pr-4">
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
                      <td className="py-2.5 pr-4 text-text-muted whitespace-nowrap">
                        {job.started_at
                          ? formatRelativeTime(job.started_at)
                          : "—"}
                      </td>
                      <td className="py-2.5 pr-4 text-text-muted whitespace-nowrap">
                        {job.created_at
                          ? formatRelativeTime(job.created_at)
                          : "—"}
                      </td>
                      <td
                        className="py-2.5 pr-4"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="flex items-center gap-2">
                          <DiscoveryJobDetailsButton
                            job={job}
                            onOpen={openJob}
                          />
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
                          {canWriteDiscovery &&
                            (job.status === "completed" ||
                              job.status === "failed") && (
                            <button
                              type="button"
                              onClick={() => handleRerun(job)}
                              disabled={isRerunning}
                              className="flex items-center gap-1 text-[11px] text-text-muted hover:text-accent transition-colors disabled:opacity-50 whitespace-nowrap"
                            >
                              <RefreshCw className="h-3 w-3" />
                              Run again
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>

          {!isLoading && shownPages > 1 && (
            <div className="px-4 pb-3">
              <PaginationBar
                page={page}
                totalPages={shownPages}
                onPrev={() => setPage((p) => Math.max(1, p - 1))}
                onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
              />
            </div>
          )}
        </div>
      </div>

      {showCreate && (
        <CreateDiscoveryModal onClose={() => setShowCreate(false)} />
      )}
    </>
  );
}
