import { CertificateExpiry } from "../components/certificate-expiry";
import { certificateUrgency, useNow } from "../lib/certificate-urgency";
import { useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useVersion } from "../api/hooks/use-system";
import { useNetworkStats } from "../api/hooks/use-networks";
import { useRecentScans } from "../api/hooks/use-scans";
import { useActiveHostCount } from "../api/hooks/use-hosts";
import { useDiscoveryJobs, useDiscoveryDiff } from "../api/hooks/use-discovery";
import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useExpiringCerts } from "../api/hooks/use-expiring-certs";
import { getErrorMessage } from "../api/errors";
import {
  useProfileRecommendations,
  useTriggerSmartScanBatch,
} from "../api/hooks/use-smart-scan";
import { StatCard } from "../components/stat-card";
import { SystemInfoCard } from "../components/system-info-card";
import { RecentScansTable } from "../components/recent-scans-table";
import { ScanActivityChart } from "../components/scan-activity-chart";
import { ScanDetailPanel, Skeleton } from "../components";
import { useToast } from "../components/toast-provider";
import { ActivityFeed } from "../components/activity-feed";
import {
  Network,
  Server,
  MonitorCheck,
  ShieldOff,
  ScanLine,
  ScanSearch,
  AlertCircle,
  Clock,
  ShieldAlert,
  Layers,
} from "lucide-react";
import { Button } from "../components/button";
import { RunScanModal } from "../components";
import { useCan } from "../lib/permissions";
import { DeviceTypeDistribution } from "../components/device-type-distribution";
import {
  hostsFilter,
  openPortHostsFilter,
  staleHostsFilter,
  STALE_HOST_AGE_MS,
} from "../lib/filter-expr";
import { formatDuration, formatRelativeTime, cn } from "../lib/utils";
import { isHostStatus } from "./hosts/search";
import type { components } from "../api/types";

type ScanResponse = components["schemas"]["handlers.ScanResponse"];

/**
 * Hosts-page search for one status: the page's status param, so its
 * dropdown shows the status, or a filter expression for any other value.
 */
function statusSearch(status: string) {
  return isHostStatus(status)
    ? { status }
    : { filter: hostsFilter({ field: "status", cmp: "is", value: status }) };
}

/** A count row that opens the hosts behind it. */
const countRowLink =
  "flex items-center gap-2 rounded -mx-1 px-1 hover:bg-surface-raised focus:outline-none focus-visible:ring-2 focus-visible:ring-border";

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? "" : "s"}`;

// ── Recent Discovery Changes widget ───────────────────────────────────────────

function RecentDiscoveryChanges() {
  const { data: jobsData, isLoading: jobsLoading } = useDiscoveryJobs({
    page: 1,
    page_size: 1,
    status: "completed",
  });

  const jobs = jobsData?.data ?? [];
  const latestJob = jobs[0] ?? null;

  const { data: diff, isLoading: diffLoading } = useDiscoveryDiff(
    latestJob?.id ?? "",
    !!latestJob,
  );

  const isLoading = jobsLoading || (!!latestJob && diffLoading);

  if (isLoading) {
    return (
      <div className="mt-6 bg-surface rounded-lg border border-border p-4">
        <p className="text-xs font-medium text-text-primary mb-3">
          Recent Discovery Changes
        </p>
        <div className="space-y-2">
          <Skeleton className="h-4 w-48" />
          <Skeleton className="h-4 w-64" />
        </div>
      </div>
    );
  }

  if (!latestJob || !diff) {
    return (
      <div className="mt-6 bg-surface rounded-lg border border-border p-4">
        <p className="text-xs font-medium text-text-primary mb-3">
          Recent Discovery Changes
        </p>
        <p className="text-xs text-text-muted">No discovery runs yet.</p>
      </div>
    );
  }

  return (
    <div className="mt-6 bg-surface rounded-lg border border-border p-4">
      <p className="text-xs font-medium text-text-primary mb-3">
        Recent Discovery Changes
      </p>
      <p className="text-xs text-text-muted mb-3">
        Last run: {latestJob.networks?.join(", ") ?? "—"}
        {latestJob.started_at
          ? ` · ${formatRelativeTime(latestJob.started_at)}`
          : ""}
      </p>
      <div className="flex items-center gap-4 text-xs flex-wrap">
        {/* The run's Changes tab lists the new, gone and changed hosts. */}
        <Link
          to="/discovery"
          search={{ job: latestJob.id, tab: "changes" }}
          className="text-success hover:underline"
          aria-label={`${plural(diff.new_hosts.length, "new host")} in the last discovery run`}
        >
          ● {diff.new_hosts.length} new
        </Link>
        <Link
          to="/discovery"
          search={{ job: latestJob.id, tab: "changes" }}
          className="text-danger hover:underline"
          aria-label={`${plural(diff.gone_hosts.length, "gone host")} in the last discovery run`}
        >
          ● {diff.gone_hosts.length} gone
        </Link>
        <Link
          to="/discovery"
          search={{ job: latestJob.id, tab: "changes" }}
          className={cn(
            "hover:underline",
            diff.changed_hosts.length > 0 ? "text-warning" : "text-text-muted",
          )}
          aria-label={`${plural(diff.changed_hosts.length, "changed host")} in the last discovery run`}
        >
          ○ {diff.changed_hosts.length} changed
        </Link>
        <span className="text-text-muted">
          {diff.unchanged_count} unchanged
        </span>
      </div>
    </div>
  );
}

// ── Status donut ──────────────────────────────────────────────────────────────

const STATUS_COLORS: Record<string, string> = {
  up: "#22c55e",
  down: "#ef4444",
  unknown: "#94a3b8",
  gone: "#64748b",
};

function StatusBreakdown({
  data,
  loading,
}: {
  data: Record<string, number> | undefined;
  loading: boolean;
}) {
  const entries = data
    ? Object.entries(data).sort(([a], [b]) => a.localeCompare(b))
    : [];
  const total = entries.reduce((s, [, v]) => s + v, 0);

  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      <p className="text-xs font-medium text-text-primary mb-3">
        Host Status
      </p>
      {loading ? (
        <div className="space-y-2">
          {[3, 2, 2, 1].map((w, i) => (
            <Skeleton key={i} className={`h-3 w-${w * 10}`} />
          ))}
        </div>
      ) : entries.length === 0 ? (
        <p className="text-xs text-text-muted">No hosts.</p>
      ) : (
        <div className="space-y-2">
          {entries.map(([status, count]) => {
            const pct = total > 0 ? Math.round((count / total) * 100) : 0;
            const color = STATUS_COLORS[status] ?? "#94a3b8";
            return (
              <Link
                key={status}
                to="/hosts"
                search={statusSearch(status)}
                className={countRowLink}
                aria-label={`${plural(count, "host")} with status ${status}`}
              >
                <span
                  className="h-2 w-2 rounded-full shrink-0"
                  style={{ backgroundColor: color }}
                />
                <span className="text-xs text-text-secondary capitalize flex-1">
                  {status}
                </span>
                <span className="text-xs font-medium text-text-primary tabular-nums">
                  {count}
                </span>
                <div className="w-20 h-1.5 rounded-full bg-surface-raised overflow-hidden">
                  <div
                    className="h-full rounded-full transition-all"
                    style={{ width: `${pct}%`, backgroundColor: color }}
                  />
                </div>
              </Link>
            );
          })}
          <Link
            to="/hosts"
            className="block text-[10px] text-text-muted pt-1 hover:underline w-fit"
          >
            {total} total hosts
          </Link>
        </div>
      )}
    </div>
  );
}

// ── OS Family distribution ────────────────────────────────────────────────────

function OSDistribution({
  data,
  loading,
}: {
  data: Array<{ family: string; count: number }> | undefined;
  loading: boolean;
}) {
  const top = data?.slice(0, 6) ?? [];
  const maxCount = top[0]?.count ?? 1;

  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      <p className="text-xs font-medium text-text-primary mb-3">
        OS Distribution
      </p>
      {loading ? (
        <div className="space-y-2">
          {[4, 3, 2, 2, 1].map((w, i) => (
            <Skeleton key={i} className={`h-3 w-${w * 10}`} />
          ))}
        </div>
      ) : top.length === 0 ? (
        <p className="text-xs text-text-muted">No OS data yet.</p>
      ) : (
        <div className="space-y-2">
          {top.map(({ family, count }) => {
            const pct = Math.round((count / maxCount) * 100);
            return (
              <Link
                key={family}
                to="/hosts"
                search={{
                  filter: hostsFilter({ field: "os_family", cmp: "is", value: family }),
                }}
                className={countRowLink}
                aria-label={`${plural(count, "host")} with OS family ${family}`}
              >
                <span className="text-xs text-text-secondary truncate flex-1 min-w-0">
                  {family}
                </span>
                <span className="text-xs font-medium text-text-primary tabular-nums shrink-0">
                  {count}
                </span>
                <div className="w-20 h-1.5 rounded-full bg-surface-raised overflow-hidden shrink-0">
                  <div
                    className="h-full rounded-full bg-accent/60 transition-all"
                    style={{ width: `${pct}%` }}
                  />
                </div>
              </Link>
            );
          })}
        </div>
      )}
    </div>
  );
}

// ── Top ports ─────────────────────────────────────────────────────────────────

function TopPorts({
  data,
  loading,
}: {
  data: Array<{ port: number; count: number }> | undefined;
  loading: boolean;
}) {
  const maxCount = data?.[0]?.count ?? 1;

  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      <p className="text-xs font-medium text-text-primary mb-3">
        Top Open Ports
      </p>
      {loading ? (
        <div className="space-y-2">
          {[3, 2, 2, 2, 1].map((w, i) => (
            <Skeleton key={i} className={`h-3 w-${w * 10}`} />
          ))}
        </div>
      ) : !data || data.length === 0 ? (
        <p className="text-xs text-text-muted">No port data yet.</p>
      ) : (
        <div className="space-y-2">
          {data.map(({ port, count }) => {
            const pct = Math.round((count / maxCount) * 100);
            return (
              <Link
                key={port}
                to="/hosts"
                search={{ filter: openPortHostsFilter(port) }}
                className={countRowLink}
                aria-label={`${plural(count, "host")} with port ${port} open`}
              >
                <span className="text-xs font-mono text-text-secondary shrink-0 w-10 text-right">
                  {port}
                </span>
                <div className="flex-1 h-1.5 rounded-full bg-surface-raised overflow-hidden">
                  <div
                    className="h-full rounded-full bg-accent/70 transition-all"
                    style={{ width: `${pct}%` }}
                  />
                </div>
                <span className="text-xs text-text-muted tabular-nums shrink-0 w-8 text-right">
                  {count}
                </span>
              </Link>
            );
          })}
        </div>
      )}
    </div>
  );
}

// ── Quick actions row ─────────────────────────────────────────────────────────

function QuickActions({
  onQuickScan,
  staleCount,
  countedAt,
  loading,
}: {
  onQuickScan: () => void;
  staleCount: number;
  /** When the stale count was fetched (ms since epoch); 0 when unknown. */
  countedAt: number;
  loading: boolean;
}) {
  const navigate = useNavigate();
  const canScan = useCan("POST", "/scans");

  function viewNewHosts() {
    const since = new Date(Date.now() - STALE_HOST_AGE_MS).toISOString().split("T")[0]!;
    const filter = hostsFilter({ field: "first_seen", cmp: "gt", value: since });
    void navigate({ to: "/hosts", search: { filter }, replace: false });
  }


  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      <p className="text-xs font-medium text-text-primary mb-3">
        Quick Actions
      </p>
      <div className="flex flex-wrap gap-2">
        {canScan && (
          <Button
            icon={<ScanLine className="h-3.5 w-3.5" />}
            onClick={onQuickScan}
            className="text-xs h-7 px-3"
          >
            Quick Scan
          </Button>
        )}
        <Button
          variant="secondary"
          icon={<ScanSearch className="h-3.5 w-3.5" />}
          onClick={() => void navigate({ to: "/discovery" })}
          className="text-xs h-7 px-3"
        >
          Discovery history
        </Button>
        <Button
          variant="secondary"
          icon={<Server className="h-3.5 w-3.5" />}
          onClick={viewNewHosts}
          className="text-xs h-7 px-3"
        >
          New Hosts
        </Button>
        {(loading || staleCount > 0) && (
          // Same rule as the stale count, with the cutoff taken from when the
          // count was fetched, so the list matches the number on screen.
          <Link
            to="/hosts"
            search={{ filter: staleHostsFilter(countedAt || undefined) }}
            className={cn(
              "flex items-center gap-1.5 text-xs px-3 h-7 rounded border transition-colors",
              "focus:outline-none focus-visible:ring-2 focus-visible:ring-border",
              staleCount > 0
                ? "border-warning/50 text-warning bg-warning/10 hover:bg-warning/15"
                : "border-border text-text-muted",
            )}
          >
            <AlertCircle className="h-3.5 w-3.5" />
            {loading ? (
              <Skeleton className="h-3 w-16 inline-block" />
            ) : (
              plural(staleCount, "stale host")
            )}
          </Link>
        )}
      </div>
    </div>
  );
}

// ── Avg scan duration widget ──────────────────────────────────────────────────

function AvgDurationCard({
  seconds,
  loading,
}: {
  seconds: number;
  loading: boolean;
}) {
  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      <div className="flex items-center gap-2 mb-1">
        <Clock className="h-3.5 w-3.5 text-text-muted" />
        <p className="text-xs font-medium text-text-primary">Avg Scan Time</p>
      </div>
      <p className="text-xs text-text-muted mb-1">Last 30 days</p>
      {loading ? (
        <Skeleton className="h-6 w-16" />
      ) : (
        <p className="text-lg font-mono font-semibold text-text-primary">
          {seconds > 0 ? formatDuration(seconds * 1000) : "—"}
        </p>
      )}
    </div>
  );
}

// ── Expiring TLS certificates widget ──────────────────────────────────────────

function ExpiringCertsWidget() {
  const { data, isLoading } = useExpiringCerts(30);
  const now = useNow();

  // Render nothing when there are no expiring certs and we're done loading.
  if (!isLoading && (!data || data.certificates.length === 0)) return null;

  const certs = data?.certificates ?? [];
  const levels = certs.map((c) => certificateUrgency(c.not_after, now)?.level);
  const criticalCount = levels.filter(
    (l) => l === "expired" || l === "critical",
  ).length;
  const warningCount = levels.filter((l) => l === "high").length;

  return (
    <div className="mt-6 bg-surface rounded-lg border border-border p-4">
      <div className="flex items-center gap-2 mb-3">
        <ShieldAlert
          className={cn(
            "h-3.5 w-3.5 shrink-0",
            criticalCount > 0
              ? "text-danger"
              : warningCount > 0
                ? "text-[#f97316]"
                : "text-warning",
          )}
        />
        <p className="text-xs font-medium text-text-primary">
          Expiring TLS Certificates
        </p>
        {!isLoading && (
          <span
            className={cn(
              "ml-auto text-xs font-semibold tabular-nums px-1.5 py-0.5 rounded",
              criticalCount > 0
                ? "bg-danger/15 text-danger"
                : "bg-warning/15 text-warning",
            )}
          >
            {certs.length}
          </span>
        )}
      </div>
      {isLoading ? (
        <div className="space-y-2">
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-3/4" />
        </div>
      ) : (
        <div className="space-y-1.5">
          {certs.slice(0, 6).map((cert) => (
            <Link
              key={`${cert.host_id}-${cert.port}`}
              to="/hosts"
              search={{ hostId: cert.host_id, certPort: cert.port }}
              className="w-full flex items-center gap-2 text-left hover:bg-surface-raised rounded px-1 py-0.5 transition-colors"
            >
              <span
                className={cn(
                  "text-xs font-mono shrink-0 min-w-14 text-right",
                )}
              >
                <CertificateExpiry value={cert.not_after} />
              </span>
              <span className="text-xs text-text-secondary font-mono shrink-0">
                {cert.host_ip}
              </span>
              {cert.hostname && (
                <span className="text-xs text-text-muted truncate">
                  {cert.hostname}
                </span>
              )}
              <span className="text-xs text-text-muted shrink-0 ml-auto font-mono">
                :{cert.port}
              </span>
              {cert.subject_cn && (
                <span className="text-xs text-text-muted truncate max-w-[120px]">
                  {cert.subject_cn}
                </span>
              )}
            </Link>
          ))}
          {certs.length > 6 && (
            <p className="text-[10px] text-text-muted pt-1">
              +{certs.length - 6} more expiring within 30 days
            </p>
          )}
        </div>
      )}
    </div>
  );
}

// ── Profile recommendations widget ───────────────────────────────────────────

function ProfileRecommendationsWidget() {
  const { data, isLoading, isError } = useProfileRecommendations();
  const triggerBatch = useTriggerSmartScanBatch();
  const canQueue = useCan("POST", "/smart-scan/trigger-batch");
  const { toast } = useToast();
  const recs = (data ?? []).filter((rec) => (rec.host_count ?? 0) > 0);

  if (!isLoading && !isError && recs.length === 0) return null;

  function queueForFamily(osFamily: string) {
    triggerBatch.mutate(
      { os_family: osFamily, stage: "port_expansion" },
      {
        onSuccess: ({ queued = 0, skipped = 0 }) => {
          const message = `Queued ${plural(queued, "scan")} for ${osFamily}. Skipped ${plural(skipped, "host")}.`;
          if (queued > 0) toast.success(message);
          else toast.error(message);
        },
        onError: (err) => toast.error(getErrorMessage(err, "Failed to queue scans.")),
      },
    );
  }

  return (
    <div className="mt-6 bg-surface rounded-lg border border-border p-4">
      <div className="flex items-center gap-2 mb-3">
        <Layers className="h-3.5 w-3.5 shrink-0 text-accent" />
        <p className="text-xs font-medium text-text-primary">
          Profile Recommendations
        </p>
        {!isLoading && !isError && (
          <span className="ml-auto text-xs font-semibold tabular-nums px-1.5 py-0.5 rounded bg-accent/15 text-accent">
            {recs.length}
          </span>
        )}
      </div>
      {isLoading ? (
        <div className="space-y-2">
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-3/4" />
        </div>
      ) : isError ? (
        <p role="alert" className="text-xs text-danger">
          Could not load profile recommendations.
        </p>
      ) : (
        <div className="space-y-1.5">
          {recs.map((rec) => {
            const family = rec.os_family ?? "";
            return (
              <div
                key={family}
                className="flex items-center gap-2 px-1 py-0.5"
              >
                {family ? (
                <Link
                  to="/hosts"
                  search={{
                    filter: hostsFilter(
                      { field: "os_family", cmp: "is", value: family },
                      { field: "status", cmp: "is", value: "up" },
                    ),
                  }}
                  className="text-xs font-mono text-text-secondary shrink-0 w-6 text-right tabular-nums rounded hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-border"
                  aria-label={`${plural(rec.host_count ?? 0, "eligible host")}. View up hosts with OS family ${family}`}
                >
                  {rec.host_count ?? 0}
                </Link>
                ) : (
                  <span className="text-xs font-mono text-text-secondary shrink-0 w-6 text-right tabular-nums">
                    {rec.host_count ?? 0}
                  </span>
                )}
                <span className="text-xs text-text-secondary capitalize flex-1 truncate">
                  {family}
                </span>
                <span className="text-xs text-text-muted truncate max-w-[140px]">
                  {rec.profile_name ?? "—"}
                </span>
                {canQueue && (
                  <button
                    type="button"
                    onClick={() => queueForFamily(family)}
                    disabled={triggerBatch.isPending || !family}
                    className="shrink-0 flex items-center gap-1 text-[10px] px-2 h-5 rounded border border-accent/40 text-accent bg-accent/10 hover:bg-accent/20 transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
                  >
                    <ScanLine className="h-2.5 w-2.5" />
                    Queue Scan
                  </button>
                )}
              </div>
            );
          })}
          <p className="text-[10px] text-text-muted pt-1">
            Hosts eligible for port expansion, grouped by OS family.
          </p>
        </div>
      )}
    </div>
  );
}

// ── Page ──────────────────────────────────────────────────────────────────────

export function DashboardPage() {
  const { data: version, isLoading: versionLoading } = useVersion();
  const { data: stats, isLoading: statsLoading } = useNetworkStats();
  const { data: recentScans, isLoading: scansLoading } = useRecentScans();
  const { data: activeHostCount, isLoading: activeHostsLoading } =
    useActiveHostCount();
  const {
    data: summary,
    isLoading: summaryLoading,
    dataUpdatedAt: summaryUpdatedAt,
  } = useStatsSummary();

  const [selectedScan, setSelectedScan] = useState<ScanResponse | null>(null);
  const [showScanModal, setShowScanModal] = useState(false);
  const [scanTargets, setScanTargets] = useState("");

  return (
    <>
      {/* System status */}
      <div className="mb-6">
        <div className="mb-3">
          <SystemInfoCard version={version} loading={versionLoading} />
        </div>

        <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
          <StatCard
            label="Networks"
            value={(stats?.networks?.total as number) ?? "—"}
            icon={Network}
            loading={statsLoading}
            href="/networks"
          />
          <StatCard
            label="Hosts"
            value={(stats?.hosts?.total as number) ?? "—"}
            icon={Server}
            loading={statsLoading}
            href="/hosts"
          />
          <StatCard
            label="Active Hosts"
            value={activeHostCount ?? "—"}
            icon={MonitorCheck}
            loading={activeHostsLoading}
            href="/hosts"
            search={statusSearch("up")}
          />
          {/* Global only: the count matches what the Exclusions page lists.
              Network-scoped exclusions are shown on each network. */}
          <StatCard
            label="Global Exclusions"
            value={(stats?.exclusions?.global as number) ?? "—"}
            icon={ShieldOff}
            loading={statsLoading}
            href="/exclusions"
          />
        </div>
      </div>

      {/* Quick actions + stale hosts */}
      <div className="mb-6">
        <QuickActions
          onQuickScan={() => setShowScanModal(true)}
          staleCount={summary?.stale_host_count ?? 0}
          countedAt={summaryUpdatedAt}
          loading={summaryLoading}
        />
      </div>

      {/* Rich stats row */}
      <div className="grid grid-cols-1 md:grid-cols-3 gap-4 mb-6">
        <StatusBreakdown
          data={summary?.hosts_by_status}
          loading={summaryLoading}
        />
        <div className="flex flex-col gap-4">
          <OSDistribution
            data={summary?.hosts_by_os_family}
            loading={summaryLoading}
          />
          <DeviceTypeDistribution
            data={summary?.hosts_by_device_type}
            loading={summaryLoading}
          />
        </div>
        <div className="flex flex-col gap-4">
          <TopPorts data={summary?.top_ports} loading={summaryLoading} />
          <AvgDurationCard
            seconds={summary?.avg_scan_duration_s ?? 0}
            loading={summaryLoading}
          />
        </div>
      </div>

      {/* Scan activity chart */}
      <div className="mb-6">
        <ScanActivityChart />
      </div>

      {/* Bottom row: recent scans + activity feed */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-6 mb-6">
        <div className="lg:col-span-2">
          <RecentScansTable
            scans={recentScans?.data}
            loading={scansLoading}
            onScanClick={(scan) => setSelectedScan(scan as ScanResponse)}
          />
        </div>
        <div>
          <ActivityFeed />
        </div>
      </div>

      {/* Recent discovery changes */}
      <RecentDiscoveryChanges />

      {/* Expiring TLS certificates */}
      <ExpiringCertsWidget />

      {/* Profile recommendations */}
      <ProfileRecommendationsWidget />

      {/* Modals / panels */}
      {selectedScan && (
        <ScanDetailPanel
          scan={selectedScan}
          onClose={() => setSelectedScan(null)}
          onScanAgain={(targets) => {
            setScanTargets(targets.join(", "));
            setShowScanModal(true);
          }}
        />
      )}
      {showScanModal && (
        <RunScanModal
          initialTarget={scanTargets}
          onClose={() => {
            setShowScanModal(false);
            setScanTargets("");
          }}
        />
      )}
    </>
  );
}
