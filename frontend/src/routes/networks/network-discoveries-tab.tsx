import { useState } from "react";
import { Play, RefreshCw, ScanSearch, TrendingUp } from "lucide-react";
import { Button } from "../../components/button";
import {
  useStartNetworkDiscovery,
  useNetworkDiscoveryJobs,
} from "../../api/hooks/use-networks";
import { useRerunDiscovery } from "../../api/hooks/use-discovery";
import { Skeleton, PaginationBar, StatusBadge } from "../../components";
import { jobStatus } from "../../lib/job-status";
import { useToast } from "../../components/toast-provider";
import { DiscoveryJobError } from "../../components/discovery-job-error";
import { DiscoveryRemoteNote } from "../../components/discovery-remote-note";
import { DiscoveryUnprivilegedNote } from "../../components/discovery-unprivileged-note";
import { useCan } from "../../lib/permissions";
import { formatRelativeTime, shownPageCount } from "../../lib/utils";
import { usePageClamp } from "../../hooks/use-page-clamp";
import {
  DISCOVERY_METHOD_LABELS,
  type DiscoveryJobResponse,
  type NetworkResponse,
} from "./constants";
import { DiscoveryJobDetailsButton } from "./discovery-job-details-button";
import { HostCountChart } from "./host-count-chart";
import { useOpenDiscoveryJob } from "./open-discovery-job";

// ── Network discoveries tab ───────────────────────────────────────────────────

interface NetworkDiscoveriesTabProps {
  network: NetworkResponse;
}

export function NetworkDiscoveriesTab({ network }: NetworkDiscoveriesTabProps) {
  const openJob = useOpenDiscoveryJob();
  const [page, setPage] = useState(1);
  const { toast } = useToast();

  const { data, isLoading, isFetching, isError } = useNetworkDiscoveryJobs(network.id ?? "", {
    page,
    page_size: 10,
  });
  usePageClamp(page, setPage, { data, isFetching });
  const jobs = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 1;
  const shownPages = shownPageCount(page, totalPages, isError);

  const canDiscover = useCan("POST", `/networks/${network.id ?? ""}/discover`);
  const canRerun = useCan("POST", "/discovery");
  const { mutate: startDiscovery } = useStartNetworkDiscovery();
  const { mutate: rerunDiscovery, isPending: isRerunning } =
    useRerunDiscovery();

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
    <div className="space-y-4">
      {/* Host count trend */}
      {network.id && (
        <section>
          <h3 className="text-xs font-medium text-text-primary mb-2 flex items-center gap-1.5">
            <TrendingUp className="h-3.5 w-3.5 text-text-muted" />
            Host count trend
          </h3>
          <HostCountChart networkId={network.id} />
        </section>
      )}

      {/* Discovery history */}
      <section>
        <div className="flex items-center justify-between mb-2">
          <h3 className="text-xs font-medium text-text-primary flex items-center gap-1.5">
            <ScanSearch className="h-3.5 w-3.5 text-text-muted" />
            Discovery history
          </h3>
          {canDiscover && (
            <Button
              variant="secondary"
              size="sm"
              className="h-6 px-2 text-[11px]"
              onClick={() =>
                startDiscovery(network.id ?? "", {
                  onSuccess: () => toast.success("Discovery job started"),
                  // The API's 400 and 409 messages say why it was refused.
                  onError: (err) => toast.error(err.message),
                })
              }
              disabled={!(network.is_active ?? false)}
              title={
                network.is_active
                  ? undefined
                  : "Enable this network to run discovery"
              }
            >
              <Play className="h-3 w-3 mr-1" />
              Run new
            </Button>
          )}
        </div>

        {isLoading ? (
          <div className="space-y-1.5">
            {[1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-10 w-full rounded" />
            ))}
          </div>
        ) : isError && jobs.length === 0 ? (
          <p className="text-xs text-danger">Failed to load discovery jobs.</p>
        ) : jobs.length === 0 ? (
          <p className="text-xs text-text-muted">
            No discovery jobs found for this network.
          </p>
        ) : (
          <div className="space-y-1.5">
            {jobs.map((job) => (
              <div
                key={job.id}
                onClick={() => openJob(job.id)}
                className="flex items-center justify-between gap-2 px-3 py-2 rounded bg-surface-raised border border-border/50 cursor-pointer hover:border-accent/50 transition-colors"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <StatusBadge status={jobStatus(job)} />
                    <span className="text-xs text-text-muted whitespace-nowrap">
                      {job.started_at
                        ? formatRelativeTime(job.started_at)
                        : "—"}
                    </span>
                  </div>
                  <div className="flex items-center gap-3 mt-0.5">
                    <span className="text-[11px] text-text-muted">
                      {job.method
                        ? (DISCOVERY_METHOD_LABELS[job.method] ?? job.method)
                        : "—"}
                    </span>
                    <DiscoveryRemoteNote remote={job.remote} />
                    <DiscoveryUnprivilegedNote
                      unprivileged={job.unprivileged}
                      remote={job.remote}
                    />
                    {job.hosts_found != null && (
                      <span className="text-[11px] text-text-secondary">
                        <span className="font-medium text-text-primary">
                          {job.hosts_found}
                        </span>{" "}
                        hosts found
                      </span>
                    )}
                    {job.status === "running" && (
                      <div className="flex items-center gap-1">
                        <div className="w-12 bg-border rounded-full h-1">
                          <div
                            className="bg-accent h-1 rounded-full"
                            style={{ width: `${job.progress ?? 0}%` }}
                          />
                        </div>
                        <span className="text-[10px] text-text-muted">
                          {job.progress ?? 0}%
                        </span>
                      </div>
                    )}
                  </div>
                  <DiscoveryJobError
                    error={job.stopped ? undefined : job.last_error}
                    className="mt-0.5"
                  />
                </div>
                <div className="shrink-0 flex items-center gap-3">
                <DiscoveryJobDetailsButton job={job} onOpen={openJob} />
                {canRerun && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      handleRerun(job);
                    }}
                    disabled={isRerunning || !(network.is_active ?? false)}
                    className="shrink-0 flex items-center gap-1 text-[11px] text-text-muted hover:text-accent transition-colors disabled:opacity-50"
                    title={
                      network.is_active
                        ? "Run again"
                        : "Enable this network to run discovery"
                    }
                  >
                    <RefreshCw className="h-3 w-3" />
                    Run again
                  </button>
                )}
                </div>
              </div>
            ))}
          </div>
        )}

        {!isLoading && shownPages > 1 && (
          <div className="mt-3">
            <PaginationBar
              page={page}
              totalPages={shownPages}
              onPrev={() => setPage((p) => Math.max(1, p - 1))}
              onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
            />
          </div>
        )}
      </section>
    </div>
  );
}
