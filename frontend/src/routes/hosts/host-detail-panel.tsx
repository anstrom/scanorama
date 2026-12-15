import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { isNotFound } from "../../api/errors";
import {
  ScanLine,
  X,
  Monitor,
  Trash2,
  Activity,
  Plus,
  FileText,
  ChevronDown,
  ChevronRight,
  ShieldCheck,
  Zap,
} from "lucide-react";
import { Button } from "../../components/button";
import { HostIdentityPanel } from "../../components/host-identity-panel";
import {
  useHost,
  useHostScans,
  useUpdateHost,
  useDeleteHost,
} from "../../api/hooks/use-hosts";
import { useHostNetworks } from "../../api/hooks/use-host-networks";
import { useToast } from "../../components/toast-provider";
import { StatusBadge, Skeleton } from "../../components";
import { formatRelativeTime } from "../../lib/utils";
import { cn } from "../../lib/utils";
import { TagInput } from "../../components/tag-input";
import { useUpdateHostTags } from "../../api/hooks/use-tags";
import { useAddHostsToGroup } from "../../api/hooks/use-groups";
import {
  useSmartScanStage,
  useTriggerSmartScan,
  type TriggerHostResponse,
} from "../../api/hooks/use-smart-scan";
import {
  HostSmartScanPreviewModal,
} from "../../components/smart-scan-preview-modal";
import { InlineEditText } from "../../components/inline-edit-text";
import { DeviceTypeEditor } from "../../components/device-type-editor";
import type { HostResponse, HostWithDetails } from "./types";
import { AlertsSection } from "./alerts-section";
import { DeviceSection } from "./device-section";

// ──────────────────────────────────────────────
// Host detail panel
// ──────────────────────────────────────────────

/** Formats a byte count as a compact human-readable string (KB/MB/GB). */
function formatBytes(bytes: number): string {
  if (bytes >= 1_000_000_000) return `${(bytes / 1_000_000_000).toFixed(1)} GB`;
  if (bytes >= 1_000_000) return `${(bytes / 1_000_000).toFixed(1)} MB`;
  if (bytes >= 1_000) return `${(bytes / 1_000).toFixed(1)} KB`;
  return `${bytes} B`;
}

/** Converts SNMP sysUptime centiseconds to a human-readable string. */
function formatSNMPUptime(cs: number): string {
  const totalSeconds = Math.floor(cs / 100);
  const days = Math.floor(totalSeconds / 86400);
  const hours = Math.floor((totalSeconds % 86400) / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const parts: string[] = [];
  if (days > 0) parts.push(`${days}d`);
  if (hours > 0) parts.push(`${hours}h`);
  parts.push(`${minutes}m`);
  return parts.join(" ");
}

function MetaRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="flex gap-2 text-xs">
      <span className="text-text-muted w-28 shrink-0">{label}</span>
      <span className="text-text-secondary break-all">{value ?? "—"}</span>
    </div>
  );
}

export function HostDetailPanel({
  host,
  onClose,
  onScan,
  allTags,
  onTagFilter,
  allGroups,
}: {
  host: HostResponse;
  onClose: () => void;
  onScan: (ip: string) => void;
  allTags: string[];
  onTagFilter: (tag: string) => void;
  allGroups: Array<{ id: string; name: string; color?: string }>;
}) {
  const { data: full, isLoading, isError, error } = useHost(host.id ?? "");
  const h = (full ?? host) as HostWithDetails;
  // Reference time for certificate expiry, captured once per panel mount so
  // render stays pure.
  const [now] = useState(() => Date.now());

  // Active detail tab. "interfaces" is only shown when SNMP interface data is
  // present; "identity" is always available.
  const [detailTab, setDetailTab] = useState<
    "overview" | "identity" | "interfaces" | "alerts"
  >("overview");
  // Controls the inline chevron panel on the Overview tab's Identity row.
  const [identityExpanded, setIdentityExpanded] = useState(false);

  // Expanded port banners: Set of "port-protocol" keys with banner expanded
  const [expandedBanners, setExpandedBanners] = useState<Set<string>>(new Set());

  function toggleBanner(port: number, protocol: string) {
    const key = `${port}-${protocol}`;
    setExpandedBanners((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }

  // Show-more state for truncated banners
  const [expandedRawBanners, setExpandedRawBanners] = useState<Set<string>>(
    new Set(),
  );

  function toggleRawBanner(key: string) {
    setExpandedRawBanners((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }

  // Tags
  const [localTags, setLocalTags] = useState<string[] | null>(null);
  const { mutateAsync: updateTags } = useUpdateHostTags();
  const displayTags = localTags ?? (h.tags ?? []);

  // Groups
  const { mutateAsync: addToGroup, isPending: isAddingToGroup } = useAddHostsToGroup();
  const [addGroupOpen, setAddGroupOpen] = useState(false);
  const hostGroupIds = new Set((h.groups ?? []).map((g) => g.id));
  const availableGroups = allGroups.filter((g) => !hostGroupIds.has(g.id));

  async function handleTagsChange(tags: string[]) {
    setLocalTags(tags);
    try {
      await updateTags({ hostId: h.id ?? "", tags });
    } catch {
      setLocalTags(null);
      toast.error("Failed to update tags.");
    }
  }

  async function handleAddToGroup(groupId: string) {
    setAddGroupOpen(false);
    try {
      await addToGroup({ groupId, hostIds: [h.id ?? ""] });
      toast.success("Host added to group.");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to add to group.");
    }
  }

  // Delete
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  // Scan history pagination
  const [scanHistoryPage, setScanHistoryPage] = useState(1);
  const SCAN_HISTORY_PAGE_SIZE = 5;
  // Scan comparison — holds at most 2 selected scan IDs
  const [selectedScanIds, setSelectedScanIds] = useState<string[]>([]);

  const { toast } = useToast();
  const { mutateAsync: updateHost, isPending: isUpdatingHost } =
    useUpdateHost();
  const { mutateAsync: deleteHost, isPending: isDeletingHost } =
    useDeleteHost();
  const { data: hostScansData, isLoading: hostScansLoading } = useHostScans(
    host.id ?? "",
    { page: scanHistoryPage, page_size: SCAN_HISTORY_PAGE_SIZE },
  );
  const { data: memberships } = useHostNetworks(host.id ?? "");

  // Smart Scan
  const [showSmartScanPreview, setShowSmartScanPreview] = useState(false);
  const { data: smartScanStage, isLoading: smartScanStageLoading } =
    useSmartScanStage(showSmartScanPreview ? (h.id ?? "") : "");
  const { mutateAsync: triggerSmartScan, isPending: isSmartScanPending } =
    useTriggerSmartScan();

  const hasPendingScan = (hostScansData?.data ?? []).some(
    (s) => s.status === "pending" || s.status === "running",
  );

  async function handleSmartScanConfirm() {
    try {
      const result = await triggerSmartScan(h.id ?? "");
      setShowSmartScanPreview(false);
      const typed = result as TriggerHostResponse;
      if (!typed.queued) {
        toast.success("No scan needed — host knowledge is sufficient.");
      } else {
        toast.success("Smart Scan queued.");
      }
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : "Failed to queue Smart Scan.",
      );
    }
  }

  async function handleDeleteHost() {
    setDeleteError(null);
    try {
      await deleteHost(h.id ?? "");
      toast.success("Host deleted");
      onClose();
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : "Delete failed.");
      setShowDeleteConfirm(false);
      toast.error(
        err instanceof Error ? err.message : "Failed to delete host.",
      );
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
        aria-label="Host details"
        className={cn(
          "fixed top-0 right-0 bottom-0 z-50",
          "w-full max-w-105",
          "bg-surface border-l border-border",
          "flex flex-col overflow-hidden",
          "shadow-xl",
        )}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-xs text-text-muted">Host</p>
            <p className="text-sm font-mono text-text-primary truncate">
              {h.ip_address ?? "—"}
            </p>
            <StatusBadge status={h.status ?? "unknown"} />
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

        {/* Tab bar — identity is always available; interfaces only shows
            when SNMP interface data is present. */}
        <div className="flex border-b border-border shrink-0">
          {(
            [
              "overview",
              "identity",
              ...(h.snmp_data?.interfaces && h.snmp_data.interfaces.length > 0
                ? (["interfaces"] as const)
                : []),
              "alerts",
            ] as const
          ).map((tab) => (
            <button
              key={tab}
              type="button"
              onClick={() => setDetailTab(tab)}
              className={cn(
                "px-5 py-2.5 text-xs font-medium capitalize transition-colors border-b-2 -mb-px",
                detailTab === tab
                  ? "border-accent text-text-primary"
                  : "border-transparent text-text-muted hover:text-text-secondary",
              )}
            >
              {tab}
            </button>
          ))}
        </div>

        {/* Body */}
        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-6">
          {isError && (
            <p className="text-xs text-danger">
              {isNotFound(error)
                ? "This host no longer exists."
                : "Failed to load host details."}
            </p>
          )}

          {detailTab === "overview" && <>

          {/* Device type */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Device type
            </h3>
            {isLoading ? (
              <Skeleton className="h-6 w-40" />
            ) : (
              <DeviceTypeEditor
                hostId={h.id ?? ""}
                type={h.device_type}
                source={h.device_type_source}
                confidence={h.device_type_confidence}
              />
            )}
          </section>

          {/* OS Detection */}
          {(isLoading || h.os_family || h.os_name || h.os_version_detail) && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3 flex items-center gap-1.5">
                <Monitor className="h-3.5 w-3.5 text-text-muted" />
                OS Detection
              </h3>
              {isLoading ? (
                <div className="space-y-2">
                  {Array.from({ length: 3 }).map((_, i) => (
                    <div key={i} className="flex gap-2">
                      <Skeleton className="h-3 w-28 shrink-0" />
                      <Skeleton className="h-3 w-40" />
                    </div>
                  ))}
                </div>
              ) : (
                <div className="space-y-2">
                  <MetaRow label="Family" value={h.os_family} />
                  <MetaRow label="Name" value={h.os_name} />
                  <MetaRow label="Version" value={h.os_version_detail} />
                  <MetaRow
                    label="Confidence"
                    value={
                      h.os_confidence != null ? (
                        <span className="flex items-center gap-1.5">
                          <span className="tabular-nums">
                            {h.os_confidence}%
                          </span>
                          <span className="w-20 h-1.5 rounded-full bg-surface-raised overflow-hidden">
                            <span
                              className="block h-full rounded-full bg-accent/70"
                              style={{ width: `${h.os_confidence}%` }}
                            />
                          </span>
                        </span>
                      ) : undefined
                    }
                  />
                </div>
              )}
            </section>
          )}

          {/* Identity */}
          <section>
            <div className="flex items-center justify-between mb-3">
              <h3 className="text-xs font-medium text-text-primary flex items-center gap-1.5">
                Identity
                {h.display_name_source && h.display_name_source !== "ip" ? (
                  <span className="text-[10px] uppercase tracking-wide text-text-muted">
                    ({h.display_name_source})
                  </span>
                ) : null}
              </h3>
              <button
                type="button"
                onClick={() => setIdentityExpanded((v) => !v)}
                className="flex items-center gap-1 text-[11px] text-text-muted hover:text-text-primary"
                aria-expanded={identityExpanded}
                aria-label={
                  identityExpanded ? "Collapse name sources" : "Expand name sources"
                }
              >
                {identityExpanded ? (
                  <ChevronDown className="h-3 w-3" />
                ) : (
                  <ChevronRight className="h-3 w-3" />
                )}
                {(h.name_candidates?.length ?? 0) > 0
                  ? `${h.name_candidates?.length ?? 0} sources`
                  : "sources"}
              </button>
            </div>
            {identityExpanded && (
              <div className="mb-4">
                <HostIdentityPanel
                  host={h}
                  mode="compact"
                  onManageClick={() => setDetailTab("identity")}
                />
              </div>
            )}
            {isLoading ? (
              <div className="space-y-2">
                {Array.from({ length: 5 }).map((_, i) => (
                  <div key={i} className="flex gap-2">
                    <Skeleton className="h-3 w-28 shrink-0" />
                    <Skeleton className="h-3 w-40" />
                  </div>
                ))}
              </div>
            ) : (
              <div className="space-y-2">
                <MetaRow label="ID" value={h.id} />
                <MetaRow
                  label="IP Address"
                  value={<span className="font-mono">{h.ip_address}</span>}
                />

                <div className="flex gap-2 text-xs">
                  <span className="text-text-muted w-28 shrink-0">Hostname</span>
                  <InlineEditText
                    value={h.hostname ?? ""}
                    placeholder="—"
                    onSave={async (value) => {
                      await updateHost({ hostId: h.id ?? "", body: { hostname: value } });
                      toast.success("Hostname updated.");
                    }}
                    disabled={isUpdatingHost}
                  />
                </div>

                <MetaRow
                  label="MAC Address"
                  value={
                    h.mac_address ? (
                      <span className="font-mono">{h.mac_address}</span>
                    ) : undefined
                  }
                />
                <MetaRow
                  label="Status"
                  value={<StatusBadge status={h.status ?? "unknown"} />}
                />
              </div>
            )}
          </section>

          {/* Tags */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Tags
            </h3>
            {isLoading ? (
              <Skeleton className="h-7 w-full rounded" />
            ) : (
              <div className="space-y-2">
                <TagInput
                  tags={displayTags}
                  allTags={allTags}
                  onChange={(tags) => void handleTagsChange(tags)}
                />
                {displayTags.length > 0 && (
                  <div className="flex flex-wrap gap-1 mt-1">
                    {displayTags.map((tag) => (
                      <button
                        key={tag}
                        type="button"
                        onClick={() => {
                          onClose();
                          onTagFilter(tag);
                        }}
                        title={`Filter by "${tag}"`}
                        className="text-[11px] text-accent/70 hover:text-accent underline-offset-2 hover:underline transition-colors"
                      >
                        filter by {tag}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
          </section>

          {/* Notes */}
          <section data-testid="notes-section">
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Notes
            </h3>
            {isLoading ? (
              <Skeleton className="h-10 w-full rounded" />
            ) : (
              <InlineEditText
                value={h.notes ?? ""}
                placeholder="No notes."
                multiline
                onSave={async (val) => {
                  // An empty string clears the stored notes.
                  await updateHost({
                    hostId: h.id ?? "",
                    body: { notes: val },
                  });
                  toast.success("Notes updated.");
                }}
              />
            )}
          </section>

          {/* Groups */}
          <section>
            <div className="flex items-center justify-between mb-3">
              <h3 className="text-xs font-medium text-text-primary">Groups</h3>
              {availableGroups.length > 0 && (
                <div className="relative">
                  <button
                    type="button"
                    onClick={() => setAddGroupOpen((o) => !o)}
                    disabled={isAddingToGroup}
                    className="text-[11px] text-text-muted hover:text-text-primary transition-colors flex items-center gap-1"
                  >
                    <Plus className="h-3 w-3" /> Add to group
                  </button>
                  {addGroupOpen && (
                    <div className="absolute right-0 top-full mt-1 z-30 w-44 bg-surface border border-border rounded-md shadow-lg py-1 max-h-40 overflow-y-auto">
                      {availableGroups.map((g) => (
                        <button
                          key={g.id}
                          type="button"
                          onClick={() => void handleAddToGroup(g.id)}
                          className="w-full text-left px-3 py-1.5 text-xs hover:bg-surface-raised flex items-center gap-2"
                        >
                          <span
                            className="h-2 w-2 rounded-full shrink-0"
                            style={{ backgroundColor: g.color ?? "#64748b" }}
                          />
                          <span className="truncate">{g.name}</span>
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              )}
            </div>
            {isLoading ? (
              <Skeleton className="h-5 w-32 rounded" />
            ) : (h.groups ?? []).length === 0 ? (
              <p className="text-xs text-text-muted">Not in any group.</p>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {(h.groups ?? []).map((g) => (
                  <span
                    key={g.id}
                    className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium border"
                    style={{
                      backgroundColor: g.color ? `${g.color}20` : undefined,
                      borderColor: g.color ? `${g.color}50` : undefined,
                      color: g.color ?? undefined,
                    }}
                  >
                    {g.name}
                  </span>
                ))}
              </div>
            )}
          </section>

          {/* Activity */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Activity
            </h3>
            {isLoading ? (
              <div className="space-y-2">
                {Array.from({ length: 3 }).map((_, i) => (
                  <div key={i} className="flex gap-2">
                    <Skeleton className="h-3 w-28 shrink-0" />
                    <Skeleton className="h-3 w-32" />
                  </div>
                ))}
              </div>
            ) : (
              <div className="space-y-2">
                <MetaRow
                  label="First seen"
                  value={
                    h.first_seen ? formatRelativeTime(h.first_seen) : undefined
                  }
                />
                <MetaRow
                  label="Last seen"
                  value={
                    h.last_seen ? formatRelativeTime(h.last_seen) : undefined
                  }
                />
                <MetaRow label="Scan count" value={h.scan_count} />
              </div>
            )}
          </section>

          {/* Network memberships */}
          {memberships && memberships.length > 0 && (
            <section data-testid="host-networks">
              <h3 className="text-xs font-medium text-text-primary mb-3">
                Member of ({memberships.length})
              </h3>
              <ul className="space-y-1">
                {memberships.map((n) => (
                  <li
                    key={n.id}
                    className="flex items-center gap-2 text-xs"
                  >
                    <span className="font-mono text-text-primary">{n.cidr}</span>
                    <span className="text-text-muted">{n.name}</span>
                  </li>
                ))}
              </ul>
            </section>
          )}

          {/* Network / Response Time */}
          {!isLoading &&
            (h.response_time_avg_ms != null || (h.timeout_count ?? 0) > 0) && (
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3 flex items-center gap-1.5">
                  <Activity className="h-3.5 w-3.5 text-text-muted" />
                  Network
                </h3>
                <div className="space-y-2">
                  {h.response_time_min_ms != null && (
                    <MetaRow
                      label="RTT min"
                      value={`${h.response_time_min_ms} ms`}
                    />
                  )}
                  {h.response_time_avg_ms != null && (
                    <MetaRow
                      label="RTT avg"
                      value={
                        <span className="flex items-center gap-1.5">
                          <span className="tabular-nums">
                            {h.response_time_avg_ms} ms
                          </span>
                          {h.response_time_avg_ms > 100 && (
                            <span className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded text-[10px] font-medium bg-warning/10 text-warning border border-warning/20">
                              Slow
                            </span>
                          )}
                        </span>
                      }
                    />
                  )}
                  {h.response_time_max_ms != null && (
                    <MetaRow
                      label="RTT max"
                      value={`${h.response_time_max_ms} ms`}
                    />
                  )}
                  {(h.timeout_count ?? 0) > 0 && (
                    <MetaRow label="Timeouts" value={h.timeout_count} />
                  )}
                </div>
              </section>
            )}

          {/* Ports */}
          <section>
            {(() => {
              const allPorts = h.ports ?? [];
              const openPorts = allPorts.filter((p) => p.state === "open");
              const otherPorts = allPorts.filter((p) => p.state !== "open");
              return (
                <>
                  <h3 className="text-xs font-medium text-text-primary mb-3">
                    {isLoading
                      ? "Open Ports"
                      : `Open Ports (${openPorts.length})`}
                  </h3>
                  {isLoading ? (
                    <div className="space-y-1.5">
                      {Array.from({ length: 4 }).map((_, i) => (
                        <Skeleton key={i} className="h-5 w-full rounded" />
                      ))}
                    </div>
                  ) : openPorts.length === 0 ? (
                    <p className="text-xs text-text-muted">
                      No open ports recorded.
                    </p>
                  ) : (
                    <div className="space-y-1">
                      {openPorts.map((p) => {
                        const portKey = `${p.port}-${p.protocol}`;
                        const banner = (h as HostWithDetails).banners?.find(
                          (b) => b.port === p.port && b.protocol === (p.protocol ?? "tcp"),
                        );
                        const cert = (h as HostWithDetails).certificates?.find(
                          (c) => c.port === p.port,
                        );
                        const hasBanner = !!banner;
                        const hasCert = !!cert;
                        const isExpanded = expandedBanners.has(portKey);
                        const certDaysLeft = cert?.not_after
                          ? Math.ceil(
                              (new Date(cert.not_after).getTime() - now) /
                                86400000,
                            )
                          : null;
                        const certUrgent =
                          certDaysLeft !== null && certDaysLeft <= 30;
                        const certColor =
                          certDaysLeft === null
                            ? ""
                            : certDaysLeft < 0
                              ? "text-danger"
                              : certDaysLeft <= 7
                                ? "text-danger"
                                : certDaysLeft <= 14
                                  ? "text-[#f97316]"
                                  : "text-warning";

                        return (
                          <div key={portKey}>
                            <div className="flex items-center justify-between gap-2 py-0.5">
                              <div className="flex items-center gap-2 min-w-0">
                                <span className="font-mono text-xs text-text-primary shrink-0">
                                  {p.port}
                                </span>
                                <span className="text-xs text-text-muted uppercase shrink-0">
                                  {p.protocol}
                                </span>
                                {p.service && (
                                  <span className="text-xs text-text-secondary truncate">
                                    {p.service}
                                  </span>
                                )}
                                {hasBanner && (
                                  <button
                                    type="button"
                                    title="Show banner details"
                                    onClick={() => toggleBanner(p.port!, p.protocol ?? "tcp")}
                                    className={cn(
                                      "shrink-0 flex items-center gap-0.5 px-1 py-0.5 rounded text-[10px] font-medium transition-colors",
                                      isExpanded
                                        ? "bg-accent/20 text-accent"
                                        : "bg-surface-raised text-text-muted hover:text-text-secondary",
                                    )}
                                  >
                                    <FileText className="h-2.5 w-2.5" />
                                    {isExpanded ? (
                                      <ChevronDown className="h-2.5 w-2.5" />
                                    ) : (
                                      <ChevronRight className="h-2.5 w-2.5" />
                                    )}
                                  </button>
                                )}
                                {hasCert && !hasBanner && (
                                  <button
                                    type="button"
                                    title="Show certificate details"
                                    onClick={() => toggleBanner(p.port!, p.protocol ?? "tcp")}
                                    className={cn(
                                      "shrink-0 flex items-center gap-0.5 px-1 py-0.5 rounded text-[10px] font-medium transition-colors",
                                      isExpanded
                                        ? "bg-accent/20 text-accent"
                                        : certUrgent
                                          ? "bg-warning/10 text-warning hover:bg-warning/20"
                                          : "bg-surface-raised text-text-muted hover:text-text-secondary",
                                    )}
                                  >
                                    <ShieldCheck className="h-2.5 w-2.5" />
                                    {isExpanded ? (
                                      <ChevronDown className="h-2.5 w-2.5" />
                                    ) : (
                                      <ChevronRight className="h-2.5 w-2.5" />
                                    )}
                                  </button>
                                )}
                              </div>
                              <span className="text-xs text-text-muted whitespace-nowrap shrink-0">
                                {p.last_seen
                                  ? formatRelativeTime(p.last_seen)
                                  : "—"}
                              </span>
                            </div>

                            {/* Inline banner/cert expansion */}
                            {isExpanded && (hasBanner || hasCert) && (
                              <div className="ml-4 mb-1 mt-0.5 text-xs bg-surface-raised rounded p-2 border border-border/50 space-y-1">
                                {banner && (
                                  <>
                                    {(banner.service || banner.version) && (
                                      <div className="flex items-center gap-2 flex-wrap">
                                        {banner.service && (
                                          <span className="text-text-secondary font-medium">
                                            {banner.service}
                                          </span>
                                        )}
                                        {banner.version && (
                                          <span className="text-text-muted">
                                            {banner.version}
                                          </span>
                                        )}
                                      </div>
                                    )}
                                    {banner.raw_banner && (() => {
                                      const rawKey = `raw-${portKey}`;
                                      const isRawExpanded = expandedRawBanners.has(rawKey);
                                      const maxLen = 200;
                                      const truncated =
                                        banner.raw_banner.length > maxLen &&
                                        !isRawExpanded;
                                      return (
                                        <div>
                                          <p className="font-mono text-[11px] text-text-muted break-all whitespace-pre-wrap">
                                            {truncated
                                              ? banner.raw_banner.slice(0, maxLen) + "…"
                                              : banner.raw_banner}
                                          </p>
                                          {banner.raw_banner.length > maxLen && (
                                            <button
                                              type="button"
                                              onClick={() => toggleRawBanner(rawKey)}
                                              className="text-[10px] text-accent hover:underline mt-0.5"
                                            >
                                              {isRawExpanded ? "show less" : "show more"}
                                            </button>
                                          )}
                                        </div>
                                      );
                                    })()}
                                  </>
                                )}
                                {cert && (
                                  <div className="space-y-0.5">
                                    {cert.subject_cn && (
                                      <div className="flex gap-2">
                                        <span className="text-text-muted w-14 shrink-0">CN</span>
                                        <span className="text-text-secondary break-all">
                                          {cert.subject_cn}
                                        </span>
                                      </div>
                                    )}
                                    {cert.not_after && (
                                      <div className="flex gap-2">
                                        <span className="text-text-muted w-14 shrink-0">
                                          Expires
                                        </span>
                                        <span
                                          className={cn(
                                            certDaysLeft !== null && certDaysLeft <= 30
                                              ? certColor
                                              : "text-text-secondary",
                                          )}
                                        >
                                          {new Date(cert.not_after).toLocaleDateString()}
                                          {certDaysLeft !== null &&
                                            (certDaysLeft < 0
                                              ? " (expired)"
                                              : ` (${certDaysLeft}d)`)}
                                        </span>
                                      </div>
                                    )}
                                    {cert.tls_version && (
                                      <div className="flex gap-2">
                                        <span className="text-text-muted w-14 shrink-0">
                                          TLS
                                        </span>
                                        <span className="text-text-secondary">
                                          {cert.tls_version}
                                        </span>
                                      </div>
                                    )}
                                  </div>
                                )}
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}

                  {!isLoading && otherPorts.length > 0 && (
                    <>
                      <h3 className="text-xs font-medium text-text-primary mt-5 mb-3">
                        {`Closed / Filtered (${otherPorts.length})`}
                      </h3>
                      <div className="flex flex-wrap gap-1.5">
                        {otherPorts.map((p) => (
                          <span
                            key={`${p.port}-${p.protocol}`}
                            title={`${p.protocol} · ${p.state} · last seen ${p.last_seen ? formatRelativeTime(p.last_seen) : "unknown"}`}
                            className="inline-block px-2 py-0.5 rounded bg-surface-raised text-xs font-mono text-text-muted border border-border"
                          >
                            {p.port}
                          </span>
                        ))}
                      </div>
                    </>
                  )}
                </>
              );
            })()}
          </section>

          {/* DNS Records */}
          {(h.dns_records ?? []).length > 0 && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                DNS Records
              </h3>
              <div className="space-y-1">
                {(h.dns_records ?? []).map((rec) => (
                  <div
                    key={rec.id}
                    className="flex items-start gap-2 text-xs py-0.5"
                  >
                    <span className="text-text-muted w-10 shrink-0 font-mono">
                      {rec.record_type}
                    </span>
                    <span className="text-text-secondary font-mono break-all">
                      {rec.value}
                    </span>
                  </div>
                ))}
              </div>
            </section>
          )}

          {/* Port Banners */}
          {(h as HostWithDetails).banners &&
            (h as HostWithDetails).banners!.length > 0 && (
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3">
                  Port Banners
                </h3>
                <div className="space-y-1">
                  {(h as HostWithDetails).banners!.map((b) => (
                    <div
                      key={b.id}
                      className="text-xs border border-border/50 rounded p-2 space-y-0.5"
                    >
                      <div className="flex items-center gap-2">
                        <span className="font-mono font-semibold text-foreground">
                          {b.port}/{b.protocol}
                        </span>
                        {b.service && (
                          <span className="text-text-secondary">{b.service}</span>
                        )}
                        {b.version && (
                          <span className="text-text-muted">{b.version}</span>
                        )}
                      </div>
                      {b.raw_banner && (
                        <p className="text-text-muted font-mono break-all whitespace-pre-wrap text-[11px]">
                          {b.raw_banner}
                        </p>
                      )}
                    </div>
                  ))}
                </div>
              </section>
            )}

          {/* TLS Certificates */}
          {(h as HostWithDetails).certificates &&
            (h as HostWithDetails).certificates!.length > 0 && (
              <section>
                <h3 className="text-xs font-medium text-text-primary mb-3">
                  TLS Certificates
                </h3>
                <div className="space-y-2">
                  {(h as HostWithDetails).certificates!.map((cert) => {
                    const expiry = cert.not_after
                      ? new Date(cert.not_after)
                      : null;
                    const daysLeft = expiry
                      ? Math.ceil(
                          (expiry.getTime() - now) / 86400000,
                        )
                      : null;
                    const expiryClass =
                      daysLeft === null
                        ? ""
                        : daysLeft < 0
                          ? "text-danger"
                          : daysLeft < 30
                            ? "text-warning"
                            : "text-text-secondary";

                    return (
                      <div
                        key={cert.id}
                        className="text-xs border border-border/50 rounded p-2 space-y-1"
                      >
                        <div className="flex items-center justify-between">
                          <span className="font-mono font-semibold text-foreground">
                            Port {cert.port}
                          </span>
                          {cert.tls_version && (
                            <span className="text-text-muted">
                              {cert.tls_version}
                            </span>
                          )}
                        </div>
                        {cert.subject_cn && (
                          <div className="text-text-secondary">
                            CN: {cert.subject_cn}
                          </div>
                        )}
                        {cert.issuer && (
                          <div className="text-text-muted">
                            Issuer: {cert.issuer}
                          </div>
                        )}
                        {cert.not_after && (
                          <div className={expiryClass}>
                            Expires:{" "}
                            {new Date(cert.not_after).toLocaleDateString()}
                            {daysLeft !== null &&
                              (daysLeft < 0
                                ? " (expired)"
                                : ` (${daysLeft}d)`)}
                          </div>
                        )}
                        {cert.sans && cert.sans.length > 0 && (
                          <div className="text-text-muted break-all">
                            SANs: {cert.sans.join(", ")}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            )}

          {/* SNMP Data */}
          {h.snmp_data && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                SNMP Device Info
              </h3>
              <div className="space-y-1.5">
                {h.snmp_data.sys_name && (
                  <MetaRow label="System Name" value={h.snmp_data.sys_name} />
                )}
                {h.snmp_data.sys_descr && (
                  <MetaRow label="Description" value={h.snmp_data.sys_descr} />
                )}
                {h.snmp_data.sys_location && (
                  <MetaRow label="Location" value={h.snmp_data.sys_location} />
                )}
                {h.snmp_data.sys_contact && (
                  <MetaRow label="Contact" value={h.snmp_data.sys_contact} />
                )}
                {h.snmp_data.sys_uptime_cs != null && (
                  <MetaRow
                    label="Uptime"
                    value={formatSNMPUptime(h.snmp_data.sys_uptime_cs)}
                  />
                )}
                {h.snmp_data.interfaces && h.snmp_data.interfaces.length > 0 && (
                  <MetaRow
                    label="Interfaces"
                    value={
                      <button
                        type="button"
                        onClick={() => setDetailTab("interfaces")}
                        className="text-accent hover:underline"
                      >
                        {h.snmp_data.if_count ?? h.snmp_data.interfaces.length} interfaces →
                      </button>
                    }
                  />
                )}
              </div>
            </section>
          )}

          {/* Scan History */}
          <section>
            <div className="flex items-center justify-between mb-3">
              <h3 className="text-xs font-medium text-text-primary">
                Scan History
              </h3>
              {selectedScanIds.length === 2 && (
                <Link
                  to="/scans/diff"
                  search={{ a: selectedScanIds[0], b: selectedScanIds[1] }}
                  className="inline-flex items-center gap-1 text-[11px] font-medium text-accent hover:underline"
                >
                  Compare →
                </Link>
              )}
            </div>
            {selectedScanIds.length === 1 && (
              <p className="text-[11px] text-text-muted mb-2">
                Select one more scan to compare
              </p>
            )}
            {hostScansLoading ? (
              <div className="space-y-2">
                {Array.from({ length: 3 }).map((_, i) => (
                  <div key={i} className="flex gap-2">
                    <Skeleton className="h-3 w-20 shrink-0" />
                    <Skeleton className="h-3 w-full" />
                  </div>
                ))}
              </div>
            ) : (hostScansData?.data ?? []).length === 0 ? (
              <p className="text-xs text-text-muted">
                No scan history for this host.
              </p>
            ) : (
              <div className="space-y-1">
                {(hostScansData?.data ?? []).map((scan) => {
                  const scanId = scan.id ?? "";
                  const isSelected = selectedScanIds.includes(scanId);
                  const isDisabled =
                    !isSelected && selectedScanIds.length >= 2;
                  return (
                    <div
                      key={scan.id}
                      className="flex items-center justify-between gap-2 py-1 border-b border-border/40 last:border-0"
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <input
                          type="checkbox"
                          aria-label={`Select scan ${scanId}`}
                          checked={isSelected}
                          disabled={isDisabled}
                          onChange={() => {
                            setSelectedScanIds((prev) =>
                              prev.includes(scanId)
                                ? prev.filter((id) => id !== scanId)
                                : [...prev, scanId],
                            );
                          }}
                          className="shrink-0 accent-accent disabled:opacity-30"
                        />
                        <StatusBadge status={scan.status ?? "unknown"} />
                        <span className="text-xs font-mono text-text-muted truncate">
                          {(scan.targets as string[] | undefined)?.join(", ") ??
                            "—"}
                        </span>
                      </div>
                      <span className="text-xs text-text-muted whitespace-nowrap shrink-0">
                        {scan.start_time
                          ? formatRelativeTime(scan.start_time)
                          : "—"}
                      </span>
                    </div>
                  );
                })}
              </div>
            )}

            {/* Pagination */}
            {!hostScansLoading &&
              (hostScansData?.pagination?.total_pages ?? 0) > 1 && (
                <div className="flex justify-between items-center mt-2 pt-2">
                  <button
                    type="button"
                    disabled={scanHistoryPage <= 1}
                    onClick={() =>
                      setScanHistoryPage((p) => Math.max(1, p - 1))
                    }
                    className="text-xs text-text-muted hover:text-text-primary disabled:opacity-40"
                  >
                    ← Prev
                  </button>
                  <span className="text-xs text-text-muted">
                    {scanHistoryPage} /{" "}
                    {hostScansData?.pagination?.total_pages ?? 1}
                  </span>
                  <button
                    type="button"
                    disabled={
                      scanHistoryPage >=
                      (hostScansData?.pagination?.total_pages ?? 1)
                    }
                    onClick={() => setScanHistoryPage((p) => p + 1)}
                    className="text-xs text-text-muted hover:text-text-primary disabled:opacity-40"
                  >
                    Next →
                  </button>
                </div>
              )}
          </section>

          {/* Device */}
          <DeviceSection h={h} />

          </> /* end overview tab */}

          {/* Identity tab — full candidate list + custom-name override */}
          {detailTab === "identity" && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                Identity
              </h3>
              <HostIdentityPanel host={h} mode="full" />
            </section>
          )}

          {/* Interfaces tab */}
          {detailTab === "interfaces" && h.snmp_data?.interfaces && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                Network Interfaces ({h.snmp_data.if_count ?? h.snmp_data.interfaces.length})
              </h3>
              <div className="overflow-x-auto -mx-1">
                <table className="w-full text-xs border-collapse">
                  <thead>
                    <tr className="text-left text-text-muted border-b border-border">
                      <th className="pb-2 pr-3 font-medium">Name</th>
                      <th className="pb-2 pr-3 font-medium">Admin</th>
                      <th className="pb-2 pr-3 font-medium">Status</th>
                      <th className="pb-2 pr-3 font-medium">Speed</th>
                      <th className="pb-2 pr-3 font-medium">MAC</th>
                      <th className="pb-2 pr-3 font-medium">RX</th>
                      <th className="pb-2 font-medium">TX</th>
                    </tr>
                  </thead>
                  <tbody>
                    {h.snmp_data.interfaces.map((iface, idx) => (
                      <tr
                        key={iface.name || String(idx)}
                        className="border-b border-border/40 last:border-0 align-top"
                      >
                        <td className="py-2 pr-3 font-mono text-text-primary">
                          {iface.name || `if${idx + 1}`}
                        </td>
                        <td className="py-2 pr-3">
                          <span
                            className={cn(
                              "inline-block w-1.5 h-1.5 rounded-full",
                              iface.admin_status === "up"
                                ? "bg-green-500"
                                : iface.admin_status === "down"
                                  ? "bg-red-500"
                                  : "bg-border",
                            )}
                            title={iface.admin_status ?? "unknown"}
                          />
                        </td>
                        <td className="py-2 pr-3">
                          <span
                            className={cn(
                              "inline-block px-1.5 py-0.5 rounded text-[10px] font-medium",
                              iface.status === "up"
                                ? "bg-green-500/10 text-green-400"
                                : iface.status === "down"
                                  ? "bg-red-500/10 text-red-400"
                                  : "bg-border/40 text-text-muted",
                            )}
                          >
                            {iface.status ?? "—"}
                          </span>
                        </td>
                        <td className="py-2 pr-3 text-text-secondary tabular-nums whitespace-nowrap">
                          {iface.speed_mbps != null && iface.speed_mbps > 0
                            ? iface.speed_mbps >= 1000
                              ? `${iface.speed_mbps / 1000} Gbps`
                              : `${iface.speed_mbps} Mbps`
                            : "—"}
                        </td>
                        <td className="py-2 pr-3 font-mono text-text-muted whitespace-nowrap">
                          {iface.mac || "—"}
                        </td>
                        <td className="py-2 pr-3 text-text-muted tabular-nums whitespace-nowrap">
                          {iface.rx_bytes != null && iface.rx_bytes > 0
                            ? formatBytes(iface.rx_bytes)
                            : "—"}
                        </td>
                        <td className="py-2 text-text-muted tabular-nums whitespace-nowrap">
                          {iface.tx_bytes != null && iface.tx_bytes > 0
                            ? formatBytes(iface.tx_bytes)
                            : "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          {/* Alerts tab */}
          {detailTab === "alerts" && (
            <AlertsSection hostID={h.id ?? ""} />
          )}
        </div>

        {/* Footer */}
        <div className="px-5 py-3 border-t border-border shrink-0 space-y-2">
          <div className="flex gap-2">
            <Button
              icon={<ScanLine className="h-3.5 w-3.5" />}
              onClick={() => {
                onClose();
                onScan(h.ip_address ?? "");
              }}
              className="flex-1 justify-center"
            >
              Scan
            </Button>
            <Button
              variant="secondary"
              icon={<Zap className="h-3.5 w-3.5" />}
              onClick={() => setShowSmartScanPreview(true)}
              disabled={hasPendingScan}
              loading={showSmartScanPreview && smartScanStageLoading}
              title={
                hasPendingScan
                  ? "A scan is already pending for this host"
                  : "Run the next recommended scan for this host"
              }
              className="flex-1 justify-center"
            >
              Smart Scan
            </Button>
          </div>

          {deleteError && (
            <p className="text-[11px] text-danger">{deleteError}</p>
          )}

          {!showDeleteConfirm ? (
            <button
              type="button"
              onClick={() => setShowDeleteConfirm(true)}
              className="w-full flex items-center justify-center gap-1.5 text-xs text-text-muted hover:text-danger transition-colors py-1"
            >
              <Trash2 className="h-3 w-3" />
              Delete host
            </button>
          ) : (
            <div className="flex items-center justify-center gap-2">
              <span className="text-xs text-text-muted">
                Permanently delete?
              </span>
              <Button
                variant="danger"
                onClick={() => void handleDeleteHost()}
                loading={isDeletingHost}
                className="text-xs h-6 px-2"
              >
                Confirm
              </Button>
              <Button
                variant="secondary"
                onClick={() => setShowDeleteConfirm(false)}
                className="text-xs h-6 px-2"
              >
                Cancel
              </Button>
            </div>
          )}
        </div>
      </div>

      {showSmartScanPreview && smartScanStage && (
        <HostSmartScanPreviewModal
          hostIp={h.ip_address ?? ""}
          stage={smartScanStage}
          isPending={isSmartScanPending}
          onConfirm={() => void handleSmartScanConfirm()}
          onClose={() => setShowSmartScanPreview(false)}
        />
      )}
    </>
  );
}
