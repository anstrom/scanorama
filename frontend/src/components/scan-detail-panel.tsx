import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { useSlowTargets } from "../api/hooks/use-slow-targets";
import { formatScanTime } from "../lib/scan-time";
import React, { useState } from "react";
import { X, Square, Trash2, RotateCw } from "lucide-react";
import { useProfile } from "../api/hooks/use-profiles";
import {
  useScanResults,
  useStopScan,
  useDeleteScan,
} from "../api/hooks/use-scans";
import { isNotFound } from "../api/errors";
import { StatusBadge } from "./status-badge";
import { Skeleton } from "./skeleton";
import { Button } from "./button";
import { PaginationBar } from "./pagination-bar";
import { useToast } from "./toast-provider";
import {
  formatDuration,
  formatRelativeTime,
  formatTargets,
  TARGETS_SHOWN,
  cn,
} from "../lib/utils";
import { hostDisplayName } from "../lib/identity-sources";
import { useCan } from "../lib/permissions";
import { SCAN_ORIGIN_LABELS, scanOrigin } from "../lib/scan-origin";
import type { components } from "../api/types";

type ScanResponse = components["schemas"]["handlers.ScanResponse"];

interface DetailPanelProps {
  scan: ScanResponse;
  onClose: () => void;
  /**
   * Open next to the host details panel instead of over the page: no
   * backdrop of its own, and on wide screens it sits left of the host panel
   * so both stay visible.
   */
  besideHostPanel?: boolean;
  /**
   * Offers "Rescan targets" on a finished scan; receives the scan's targets so
   * the caller can open the run-scan dialog prefilled with them.
   */
  onScanAgain?: (targets: string[]) => void;
  /** Called with the scan id after it is deleted from the panel. */
  onDeleted?: (id: string) => void;
}

function MetaRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="flex gap-2 text-xs">
      <span className="text-text-muted w-28 shrink-0">{label}</span>
      <span className="text-text-secondary min-w-0 wrap-break-word">
        {value ?? "—"}
      </span>
    </div>
  );
}

const PROTOCOL_LABELS: Record<string, string> = {
  T: "TCP",
  U: "UDP",
  S: "SCTP",
};

// formatPortSpec makes an nmap port list readable: "T:22,80,U:53" becomes
// "TCP: 22, 80; UDP: 53". A prefix applies to every port up to the next one,
// and ports before the first prefix stay unlabeled.
function formatPortSpec(spec: string | undefined): string | undefined {
  const groups: { label?: string; ports: string[] }[] = [{ ports: [] }];
  for (const token of (spec ?? "").split(",")) {
    const [, prefix, port = ""] = /^\s*(?:([TUS]):)?(.*)$/i.exec(token) ?? [];
    if (prefix) {
      groups.push({ label: PROTOCOL_LABELS[prefix.toUpperCase()], ports: [] });
    }
    if (port.trim()) groups[groups.length - 1].ports.push(port.trim());
  }
  const parts = groups
    .filter((g) => g.ports.length > 0)
    .map((g) => (g.label ? `${g.label}: ` : "") + g.ports.join(", "));
  return parts.length > 0 ? parts.join("; ") : undefined;
}

// TargetList shows a count of a scan's targets that expands to the full
// list, for a scan whose header shows only the first few.
function TargetList({ targets }: { targets: string[] }) {
  return (
    <details>
      <summary className="cursor-pointer">{targets.length} targets</summary>
      <ul className="mt-1 font-mono columns-2">
        {targets.map((t, i) => (
          // An ad-hoc scan may repeat a target, so the index keeps keys unique.
          <li key={`${i}-${t}`}>{t}</li>
        ))}
      </ul>
    </details>
  );
}

// SkippedTargets lists the targets nmap did not scan and why, collapsed when
// there are more than a few. total also counts targets left out of the list.
function SkippedTargets({
  targets,
  total,
}: {
  targets: NonNullable<ScanResponse["skipped_targets"]>;
  total: number;
}) {
  const list = (
    <ul className="space-y-0.5">
      {targets.map((t) => (
        <li key={t.target}>
          <span className="font-mono">{t.target}</span>: {t.reason}
        </li>
      ))}
    </ul>
  );
  if (total <= TARGETS_SHOWN) return list;
  return (
    <details>
      <summary className="cursor-pointer">{total} targets</summary>
      <div className="mt-1">{list}</div>
      {total > targets.length && (
        <p className="mt-1">
          Showing the first {targets.length} of {total}.
        </p>
      )}
    </details>
  );
}

function TimeoutTargets({ scanId }: { scanId: string }) {
  const { data, isLoading, isError } = useSlowTargets([], false, scanId);
  return (
    <section className="space-y-2 rounded border border-border p-3 text-xs text-text-secondary">
      <h3 className="font-medium text-text-primary">Timeout review</h3>
      {isLoading ? (
        <Skeleton className="h-4 w-full" />
      ) : isError ? (
        <p>Could not load target timings.</p>
      ) : !data?.total ? (
        <p>
          No matching hosts are flagged as slow. Scans with service or OS detection do not count toward this flag.
          This run may have timed out before it saved measurements.
        </p>
      ) : (
        <>
          <p>
            These targets were slow in their latest measured scan without service or OS detection.
            That alone cannot establish the cause of this timeout.
          </p>
          <ul className="space-y-1">
            {data.hosts.map((h) => (
              <li key={h.id} className="flex flex-wrap justify-between gap-1">
                <a className="font-mono text-accent hover:underline" href={`/hosts?hostId=${h.id}`}>{h.ip_address}</a>
                <span className="tabular-nums">{formatScanTime(h.scan_duration_ms, h.scan_port_count)}</span>
              </li>
            ))}
          </ul>
          {data.total > data.hosts.length && <p>Showing the slowest {data.hosts.length} of {data.total}.</p>}
          <p>Review each host’s scan history. Consider “Exclude slow targets” for a retry or exclude a host from scheduled scans in Hosts.</p>
        </>
      )}
    </section>
  );
}

function ResultsSkeletonRows({ count }: { count: number }) {
  return (
    <>
      {Array.from({ length: count }).map((_, i) => (
        <tr key={i} className="border-b border-border/50">
          <td className="py-2 pr-3">
            <Skeleton className="h-3 w-24" />
          </td>
          <td className="py-2 pr-3">
            <Skeleton className="h-3 w-28" />
          </td>
          <td className="py-2 pr-3">
            <Skeleton className="h-3 w-10" />
          </td>
          <td className="py-2 pr-3">
            <Skeleton className="h-3 w-8" />
          </td>
          <td className="py-2 pr-3">
            <Skeleton className="h-3 w-12" />
          </td>
          <td className="py-2">
            <Skeleton className="h-3 w-16" />
          </td>
        </tr>
      ))}
    </>
  );
}

type ScanSummary = components["schemas"]["db.ScanSummary"];
type ScanResult = components["schemas"]["handlers.ScanResult"];

// Port-state counts for the whole scan, sorted by state name, omitting
// states with no ports. Ports in a state the summary doesn't break out
// (e.g. "unknown") are counted from the remainder of the total.
function summaryPortCounts(summary: ScanSummary): [string, number][] {
  const counts: Record<string, number> = {
    closed: summary.closed_ports ?? 0,
    filtered: summary.filtered_ports ?? 0,
    open: summary.open_ports ?? 0,
  };
  const known = counts.closed + counts.filtered + counts.open;
  counts.unknown = Math.max((summary.total_ports ?? 0) - known, 0);
  return Object.entries(counts)
    .filter(([, count]) => count > 0)
    .sort(([a], [b]) => a.localeCompare(b));
}

// Port-state counts for the results on one page, sorted by state name.
function pagePortCounts(results: ScanResult[]): [string, number][] {
  const counts = results.reduce<Record<string, number>>((acc, r) => {
    const state = r.state ?? "unknown";
    acc[state] = (acc[state] ?? 0) + 1;
    return acc;
  }, {});
  return Object.entries(counts).sort(([a], [b]) => a.localeCompare(b));
}

export function ScanDetailPanel({
  scan,
  onClose,
  besideHostPanel = false,
  onScanAgain,
  onDeleted,
}: DetailPanelProps) {
  const { data: profileData, isLoading: profileLoading } = useProfile(
    scan.profile_id,
  );
  // The results page belongs to the scan it was chosen for, so switching to
  // another scan starts again at page 1.
  const [pageState, setPageState] = useState({ scanId: scan.id, page: 1 });
  const page = pageState.scanId === scan.id ? pageState.page : 1;
  const setPage = (next: number) =>
    setPageState({ scanId: scan.id, page: next });
  const {
    data: resultsData,
    isLoading: resultsLoading,
    isError: resultsError,
  } = useScanResults(scan.id ?? "", scan.status, page, { state: "open" });

  const dismissProps = useDialogDismiss(onClose, { trapFocus: false });
  const { toast } = useToast();
  const { mutateAsync: stopScan, isPending: isStopping } = useStopScan();
  const { mutateAsync: deleteScan, isPending: isDeleting } = useDeleteScan();
  const [deleteConfirm, setDeleteConfirm] = useState(false);

  const canStop = useCan("POST", `/scans/${scan.id ?? ""}/stop`);
  const canRescan = useCan("POST", "/scans");
  const canDelete = useCan("DELETE", `/scans/${scan.id ?? ""}`);

  const isActive = scan.status === "pending" || scan.status === "running";
  const isTerminal = scan.status === "completed" || scan.status === "failed";

  async function handleStop() {
    try {
      await stopScan(scan.id ?? "");
      toast.success("Scan stopped");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to stop scan.");
    }
  }

  const rescanTargets = (scan.targets ?? []).filter(Boolean);
  const skippedTargets = scan.skipped_targets ?? [];
  // A message that names rejected targets may contain "timeout" in a name.
  const timedOut =
    scan.status === "failed" &&
    /timed? out|timeout|deadline exceeded/i.test(scan.error_message ?? "") &&
    !scan.error_message?.includes("nmap scanned no targets");

  async function handleDelete() {
    try {
      await deleteScan(scan.id ?? "");
      toast.success("Scan deleted");
      onDeleted?.(scan.id ?? "");
      onClose();
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : "Failed to delete scan.",
      );
      setDeleteConfirm(false);
    }
  }

  const openResults = resultsData?.results ?? [];
  const totalResults =
    resultsData?.pagination?.total_items ?? openResults.length;
  const totalPages = resultsData?.pagination?.total_pages ?? 1;
  const pageSize = resultsData?.pagination?.page_size ?? openResults.length;
  const firstShown = (page - 1) * pageSize + 1;
  const lastShown = firstShown + openResults.length - 1;

  // Totals for the whole scan come from the response summary; the results
  // array only holds the current page. When the server couldn't compute the
  // summary it sends zeros, so with results present fall back to this page.
  const summary = resultsData?.summary;
  const hasSummary = summary != null && (summary.total_ports ?? 0) > 0;
  const portCounts = hasSummary
    ? summaryPortCounts(summary)
    : pagePortCounts(openResults);
  // Without results, the scan's own count is all there is.
  const openPortCount = resultsData
    ? (resultsData.pagination?.total_items ??
      (hasSummary ? (summary.open_ports ?? 0) : openResults.length))
    : (scan.open_ports ?? 0);

  // Only the summary covers hosts with closed ports. An open-only page can't
  // establish the whole scan was of a single host.
  const scanHostCount = hasSummary ? summary.total_hosts : undefined;

  // Result rows can't show how many hosts answered: one whose ports nmap
  // collapsed into a single line leaves none. A completed scan's own hosts_up
  // is the count; the rows are the fallback for a scan that didn't record it.
  const pageHostCount = new Set(openResults.map((r) => r.host_ip).filter(Boolean)).size;
  const respondingHosts =
    (scan.status === "completed" ? scan.hosts_up : undefined) ??
    (scanHostCount || undefined) ??
    (totalPages <= 1 && pageHostCount > 0 ? pageHostCount : undefined);

  // The server usually copies `ports` into `ports_scanned`; don't list it twice.
  const portsScanned =
    scan.ports_scanned === scan.ports
      ? undefined
      : formatPortSpec(scan.ports_scanned);
  const showPortsScanned =
    resultsLoading || portCounts.length > 0 || portsScanned !== undefined;

  // OS info belongs to a single host, so it is only shown when the scan
  // covered exactly one host; for a multi-host scan any one row's OS would
  // describe whichever host happens to be on the current page.
  const { data: closedOnlyHost } = useScanResults(
    scanHostCount === 1 && hasSummary && totalResults === 0 ? (scan.id ?? "") : "",
    scan.status,
    1,
    { pageSize: 1 },
  );
  const osInfo =
    scanHostCount === 1
      ? (closedOnlyHost?.results ?? openResults).find((r) => r.os_name || r.os_family)
      : undefined;
  const osLabel = osInfo
    ? [
        osInfo.os_name,
        osInfo.os_confidence != null
          ? `(${osInfo.os_confidence}% confidence)`
          : null,
      ]
        .filter(Boolean)
        .join(" ")
    : undefined;

  return (
    <>
      {/* Backdrop; beside the host panel, that panel's backdrop serves both. */}
      {!besideHostPanel && (
        <div
          className="fixed inset-0 bg-black/40 z-40"
          onClick={onClose}
          aria-hidden="true"
        />
      )}

      {/* Panel */}
      <div
        {...dismissProps}
        role="dialog"
        aria-label="Scan details"
        className={cn(
          "fixed top-0 right-0 bottom-0 z-50",
          // The host panel is max-w-105 (420px) wide and this one 480px: dock
          // left of it only from lg (1024px), where both fit; narrower
          // windows keep the overlay.
          besideHostPanel && "lg:right-105 lg:border-r",
          "w-full max-w-120",
          "bg-surface border-l border-border",
          "flex flex-col overflow-hidden",
          "shadow-xl",
        )}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-xs text-text-muted">Scan targets</p>
            <p
              className="text-sm font-mono text-text-primary truncate"
              title={scan.targets?.join(", ")}
            >
              {formatTargets(scan.targets)}
            </p>
            <StatusBadge
              status={scan.status ?? "unknown"}
              className="self-start"
            />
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

        {/* Action bar */}
        {((isActive && canStop) || (isTerminal && (canRescan || canDelete))) && (
          <div className="flex items-center gap-2 px-5 py-2.5 border-b border-border shrink-0 bg-surface-raised/30">
            {isActive && canStop && (
              <Button
                variant="secondary"
                size="sm"
                icon={<Square className="h-3 w-3" />}
                loading={isStopping}
                onClick={handleStop}
              >
                Stop scan
              </Button>
            )}
            {isTerminal && canRescan && onScanAgain && rescanTargets.length > 0 && (
              <Button
                variant="secondary"
                size="sm"
                icon={<RotateCw className="h-3 w-3" />}
                onClick={() => onScanAgain(rescanTargets)}
              >
                Rescan targets
              </Button>
            )}
            {isTerminal &&
              canDelete &&
              (deleteConfirm ? (
                <div className="flex items-center gap-2">
                  <span className="text-xs text-text-muted">
                    Delete this scan?
                  </span>
                  <Button
                    variant="danger"
                    size="sm"
                    loading={isDeleting}
                    onClick={handleDelete}
                  >
                    Confirm
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={isDeleting}
                    onClick={() => setDeleteConfirm(false)}
                  >
                    Cancel
                  </Button>
                </div>
              ) : (
                <Button
                  variant="ghost"
                  size="sm"
                  icon={<Trash2 className="h-3 w-3 text-danger" />}
                  className="text-danger hover:text-danger hover:bg-danger/10"
                  onClick={() => setDeleteConfirm(true)}
                >
                  Delete
                </Button>
              ))}
          </div>
        )}

        {/* Scrollable body */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-6">
          {/* Metadata */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Details
            </h3>
            <div className="space-y-2">
              <MetaRow label="ID" value={scan.id} />
              <MetaRow label="Name" value={scan.name} />
              <MetaRow label="Origin" value={SCAN_ORIGIN_LABELS[scanOrigin(scan)]} />
              {(scan.targets?.length ?? 0) > TARGETS_SHOWN && (
                <MetaRow
                  label="Targets"
                  value={<TargetList targets={scan.targets ?? []} />}
                />
              )}
              {skippedTargets.length > 0 && (
                <MetaRow
                  label="Skipped targets"
                  value={
                    <SkippedTargets
                      targets={skippedTargets}
                      total={scan.skipped_target_count ?? skippedTargets.length}
                    />
                  }
                />
              )}
              {scan.profile_id && (
                <MetaRow
                  label="Profile"
                  value={
                    profileLoading ? (
                      <Skeleton className="h-3 w-28 inline-block" />
                    ) : (
                      (profileData?.name ?? scan.profile_id)
                    )
                  }
                />
              )}
              <MetaRow label="Scan type" value={scan.scan_type} />
              <MetaRow label="Ports" value={formatPortSpec(scan.ports)} />
              {!resultsLoading && osInfo && (
                <>
                  <MetaRow label="OS" value={osLabel} />
                  {osInfo.os_family && (
                    <MetaRow label="OS family" value={osInfo.os_family} />
                  )}
                  {osInfo.os_version && (
                    <MetaRow label="OS version" value={osInfo.os_version} />
                  )}
                </>
              )}
              <MetaRow
                label="Hosts"
                value={
                  resultsLoading
                    ? "…"
                    : respondingHosts != null
                      ? `${respondingHosts} responding`
                      : undefined
                }
              />
              <MetaRow
                label="Completed"
                value={
                  scan.completed_at
                    ? formatRelativeTime(scan.completed_at)
                    : undefined
                }
              />
              <MetaRow label="Duration" value={
                  scan.duration_ms != null
                    ? formatDuration(scan.duration_ms)
                    : undefined
                }
              />
              {showPortsScanned && (
                <MetaRow
                  label="Ports scanned"
                  value={
                    resultsLoading ? (
                      "…"
                    ) : portCounts.length > 0 ? (
                      <span className="flex flex-wrap gap-2">
                        {portCounts.map(([state, count]) => (
                          <span key={state} className="flex items-center gap-1">
                            <StatusBadge status={state} />
                            <span className="tabular-nums text-text-secondary">
                              {count}
                            </span>
                          </span>
                        ))}
                      </span>
                    ) : (
                      portsScanned
                    )
                  }
                />
              )}
              {scan.nmap_version && (
                <MetaRow label="nmap" value={scan.nmap_version} />
              )}
              {scan.error_message && (
                <MetaRow
                  label="Error"
                  value={
                    <span className="text-danger">{scan.error_message}</span>
                  }
                />
              )}
            </div>
          </section>

          {scan.id && timedOut && (
            <TimeoutTargets scanId={scan.id} />
          )}

          {/* Results */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              {resultsLoading ? "Results" : `Open Ports (${openPortCount})`}
            </h3>

            {resultsError ? (
              <p className="text-xs text-danger">
                {isNotFound(resultsError)
                  ? "Scan results are no longer available."
                  : "Failed to load scan results."}
              </p>
            ) : resultsLoading ? (
              <div className="overflow-x-auto">
                <table className="w-full text-xs">
                  <thead>
                    <tr className="border-b border-border text-text-muted">
                      <th className="text-left font-medium pb-2 pr-3">
                        Host IP
                      </th>
                      <th className="text-left font-medium pb-2 pr-3">
                        Hostname
                      </th>
                      <th className="text-left font-medium pb-2 pr-3">Port</th>
                      <th className="text-left font-medium pb-2 pr-3">
                        Protocol
                      </th>
                      <th className="text-left font-medium pb-2">Service</th>
                    </tr>
                  </thead>
                  <tbody>
                    <ResultsSkeletonRows count={5} />
                  </tbody>
                </table>
              </div>
            ) : openResults.length === 0 ? (
              <p className="text-xs text-text-muted">
                {hasSummary || (respondingHosts ?? 0) > 0
                  ? "No open ports found."
                  : "No results found."}
              </p>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-xs">
                  <thead>
                    <tr className="border-b border-border text-text-muted">
                      <th className="text-left font-medium pb-2 pr-3">
                        Host IP
                      </th>
                      <th className="text-left font-medium pb-2 pr-3">
                        Hostname
                      </th>
                      <th className="text-left font-medium pb-2 pr-3">Port</th>
                      <th className="text-left font-medium pb-2 pr-3">
                        Protocol
                      </th>
                      <th className="text-left font-medium pb-2">Service</th>
                    </tr>
                  </thead>
                  <tbody>
                    {openResults.map((r, idx) => (
                      <tr
                        key={r.id ?? idx}
                        className="border-b border-border/50 last:border-0"
                      >
                        <td className="py-2 pr-3 font-mono text-text-primary whitespace-nowrap">
                          {r.host_ip ?? "—"}
                        </td>
                        <td className="py-2 pr-3 text-text-secondary">
                          {hostDisplayName(r) ?? "—"}
                        </td>
                        <td className="py-2 pr-3 font-mono text-text-secondary tabular-nums">
                          {r.port ?? "—"}
                        </td>
                        <td className="py-2 pr-3 text-text-muted">
                          {r.protocol ?? "—"}
                        </td>
                        <td className="py-2 text-text-secondary">
                          {r.service ?? "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}

            {!resultsLoading && !resultsError && totalPages > 1 && (
              <div className="mt-3">
                <p className="text-xs text-text-muted tabular-nums">
                  Results {firstShown}–{lastShown} of {totalResults}
                </p>
                <PaginationBar
                  page={page}
                  totalPages={totalPages}
                  onPrev={() => setPage(page - 1)}
                  onNext={() => setPage(page + 1)}
                  className="mt-2"
                />
              </div>
            )}
          </section>
        </div>
      </div>
    </>
  );
}
