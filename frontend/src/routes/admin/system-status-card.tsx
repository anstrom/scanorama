import {
  Server,
  Database,
  Clock,
  GitCommit,
  Package,
  AlertCircle,
  Radar,
  TriangleAlert,
} from "lucide-react";
import { useAdminStatus, useVersion } from "../../api/hooks/use-system";
import { StatusBadge, Skeleton } from "../../components";
import { cn, formatRelativeTime } from "../../lib/utils";
import { HealthBadge, InfoRow } from "./shared";
import type { components } from "../../api/types";

type NmapInfo = components["schemas"]["api.AdminNmapInfo"];

// NmapValue shows the nmap version, flagging a missing or outdated nmap.
function NmapValue({ nmap }: { nmap: NmapInfo | undefined }) {
  if (!nmap) return <>—</>;
  if (!nmap.found) {
    return (
      <span className="text-danger" title={nmap.error}>
        not found
      </span>
    );
  }
  if (!nmap.version) {
    return (
      <span className="text-text-muted" title={nmap.error}>
        unknown
      </span>
    );
  }
  return (
    <span title={nmap.path}>
      {nmap.version}
      {nmap.outdated && (
        <span className="ml-1.5 font-sans text-warning">outdated</span>
      )}
    </span>
  );
}

// ── Section 1 — System Status ──────────────────────────────────────────────────

export function SystemStatusCard() {
  const {
    data: adminStatus,
    isLoading: statusLoading,
    error: statusError,
  } = useAdminStatus();
  const { data: version, isLoading: versionLoading } = useVersion();

  // The actual shape returned by the Go handler (fields beyond the generated types)
  const status = adminStatus as Record<string, unknown> | undefined;
  const serverInfo = (status?.server_info ?? {}) as Record<string, unknown>;
  const ver = version as Record<string, unknown> | undefined;

  const healthStatus =
    (status?.admin_status as string | undefined) ?? "unknown";
  const serverAddress = (serverInfo.address as string | undefined) ?? "—";
  const database = adminStatus?.database;
  const nmap = adminStatus?.nmap;
  const dbStatus = !database
    ? null
    : database.configured === false
      ? "not configured"
      : database.connected
        ? "connected"
        : "disconnected";

  const versionStr = (ver?.version as string | undefined) ?? "—";
  const commitStr = (ver?.commit as string | undefined) ?? null;
  const buildTimeStr = (ver?.build_time as string | undefined) ?? null;

  if (statusLoading || versionLoading) {
    return (
      <div className="bg-surface rounded-lg border border-border p-4">
        <div className="flex items-center gap-2 mb-4">
          <Server className="h-4 w-4 text-text-muted" />
          <Skeleton className="h-3.5 w-28" />
        </div>
        <div className="space-y-3">
          <Skeleton className="h-3 w-20" />
          <Skeleton className="h-3 w-48" />
          <div className="h-px bg-border my-3" />
          <div className="grid grid-cols-3 gap-4">
            <Skeleton className="h-8 rounded" />
            <Skeleton className="h-8 rounded" />
            <Skeleton className="h-8 rounded" />
          </div>
        </div>
      </div>
    );
  }

  if (statusError) {
    return (
      <div className="bg-surface rounded-lg border border-border p-4">
        <div className="flex items-center gap-2 text-danger text-xs">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span>
            Failed to load system status. Check your connection or API key.
          </span>
        </div>
      </div>
    );
  }

  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      {/* Header */}
      <div className="flex items-center justify-between mb-4">
        <div className="flex items-center gap-2">
          <Server className="h-4 w-4 text-text-muted" />
          <span className="text-xs font-medium text-text-primary">
            System Status
          </span>
        </div>
        <HealthBadge status={healthStatus} />
      </div>

      {/* Status grid */}
      <div className="grid grid-cols-2 md:grid-cols-3 gap-x-6 gap-y-4 mb-4">
        <InfoRow icon={Server} label="API address" value={serverAddress} mono />

        {dbStatus ? (
          <InfoRow
            icon={Database}
            label="Database"
            value={
              <span title={database?.error}>
                <StatusBadge status={dbStatus} />
              </span>
            }
          />
        ) : (
          <InfoRow icon={Database} label="Database" value="—" />
        )}

        <InfoRow
          icon={Radar}
          label="nmap"
          value={<NmapValue nmap={nmap} />}
          mono
        />

        <InfoRow
          icon={Clock}
          label="Timestamp"
          value={
            status?.timestamp
              ? formatRelativeTime(status.timestamp as string)
              : "—"
          }
        />
      </div>

      {nmap?.outdated && (
        <div
          role="status"
          className="flex items-start gap-2 mb-4 text-xs text-warning"
        >
          <TriangleAlert className="h-3.5 w-3.5 shrink-0 mt-0.5" />
          <span>
            nmap {nmap.version} is older than the recommended{" "}
            {nmap.recommended_minimum}. Service and OS identification use its
            older fingerprint databases. See &ldquo;Getting a current
            nmap&rdquo; in the deployment guide.
          </span>
        </div>
      )}

      <div className="h-px bg-border mb-4" />

      {/* Build info */}
      <div className="grid grid-cols-3 gap-x-4 gap-y-3">
        <div className="flex flex-col gap-1 min-w-0">
          <div className="flex items-center gap-1 text-text-muted">
            <Package className="h-3 w-3 shrink-0" />
            <span className="text-[10px] uppercase tracking-wide">Version</span>
          </div>
          <span className="text-xs font-mono text-text-primary truncate">
            {versionStr}
          </span>
        </div>

        <div className="flex flex-col gap-1 min-w-0">
          <div className="flex items-center gap-1 text-text-muted">
            <GitCommit className="h-3 w-3 shrink-0" />
            <span className="text-[10px] uppercase tracking-wide">Commit</span>
          </div>
          <span
            className={cn(
              "text-xs font-mono truncate",
              commitStr && commitStr !== "none"
                ? "text-text-primary"
                : "text-text-muted",
            )}
          >
            {commitStr && commitStr !== "none" ? commitStr : "—"}
          </span>
        </div>

        <div className="flex flex-col gap-1 min-w-0">
          <div className="flex items-center gap-1 text-text-muted">
            <Clock className="h-3 w-3 shrink-0" />
            <span className="text-[10px] uppercase tracking-wide">Built</span>
          </div>
          <span
            className={cn(
              "text-xs truncate",
              buildTimeStr && buildTimeStr !== "unknown"
                ? "text-text-secondary"
                : "text-text-muted",
            )}
          >
            {buildTimeStr && buildTimeStr !== "unknown"
              ? (() => {
                  try {
                    return new Date(buildTimeStr).toLocaleString(undefined, {
                      year: "numeric",
                      month: "short",
                      day: "numeric",
                      hour: "2-digit",
                      minute: "2-digit",
                    });
                  } catch {
                    return buildTimeStr;
                  }
                })()
              : "—"}
          </span>
        </div>
      </div>
    </div>
  );
}
