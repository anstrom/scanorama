import { formatScanTime } from "../../lib/scan-time";
import { HostSpeed } from "./host-speed";
import { useNow } from "../../lib/certificate-urgency";
import { Fragment, useState } from "react";
import { Link } from "@tanstack/react-router";
import { isNotFound } from "../../api/errors";
import {
  ScanLine,
  X,
  Monitor,
  Trash2,
  Activity,
  Plus,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  History,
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
import { HostScanPanel } from "./host-scan-panel";
import { RunScanModal, StatusBadge, Skeleton } from "../../components";
import { formatAbsoluteTime, formatRelativeTime } from "../../lib/utils";
import { cn, formatTargets } from "../../lib/utils";
import { ReadOnlyScope, useCan } from "../../lib/permissions";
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
import { useHostScanRefresh } from "../../hooks/use-host-scan-refresh";
import { InlineEditText } from "../../components/inline-edit-text";
import { DeviceTypeEditor } from "../../components/device-type-editor";
import { OSEditor } from "../../components/os-editor";
import type { HostResponse, HostWithDetails } from "./types";
import { AlertsSection } from "./alerts-section";
import { DeviceSection } from "./device-section";
import { AddressCandidatesSection } from "./address-candidates-section";
import { AddressDecisionHistory } from "./address-decision-history";
import { IdentityDecisionHistory } from "./identity-decision-history";
import { IdentityMatchesSection } from "./identity-matches-section";
import { MetaRow } from "./meta-row";
import { ObservationsSection } from "./observations-section";
import { PortsAndServicesSection } from "./services-section";
import { InterfacesSection, SNMPSection } from "./snmp-section";
import { useBannerExpansion } from "./use-banner-expansion";

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Show when the host retired and link to the current occupant, if known. */
function HistoricalNotice({
  retiredAt,
  currentHostId,
}: {
  retiredAt: string;
  currentHostId?: string;
}) {
  const retired = new Date(retiredAt);
  const valid = !Number.isNaN(retired.getTime());
  return (
    <div
      role="note"
      aria-label="Historical record"
      className="px-5 py-3 border-b border-warning/30 bg-warning/10 text-xs space-y-1.5 shrink-0"
    >
      <p className="font-medium text-warning flex items-center gap-1.5">
        <History className="h-3.5 w-3.5" aria-hidden="true" />
        Historical record — read-only
      </p>
      <p className="text-text-secondary">
        Retired{" "}
        <time dateTime={retiredAt} className="font-medium text-text-primary">
          {valid ? formatAbsoluteTime(retired) : retiredAt}
        </time>
        {valid && ` (${formatRelativeTime(retiredAt)})`}. These details belong
        to the former occupant of this address.
      </p>
      {currentHostId ? (
        <Link
          from="/hosts"
          to="/hosts"
          search={(prev) => ({ ...prev, hostId: currentHostId, certPort: undefined })}
          resetScroll={false}
          className="inline-flex items-center gap-1 font-medium text-accent hover:underline"
        >
          Open current host →
        </Link>
      ) : (
        <p className="text-text-muted">No current host at this address.</p>
      )}
    </div>
  );
}

/** Position in the hosts list, and how to step to the host before or after. */
export interface HostListNav {
  /** E.g. "3 of 58". */
  position: string;
  /** Undefined when there is no host before (or after). */
  onPrev?: () => void;
  onNext?: () => void;
}

// ──────────────────────────────────────────────
// Host detail panel
// ──────────────────────────────────────────────

export function HostDetailPanel({
  host,
  certPort,
  onClose,
  allTags,
  onTagFilter,
  allGroups,
  listNav,
}: {
  certPort?: number;
  host: HostResponse;
  onClose: () => void;
  allTags: string[];
  onTagFilter: (tag: string) => void;
  allGroups: Array<{ id: string; name: string; color?: string }>;
  /** Steps through the hosts of the list the panel was opened from. */
  listNav?: HostListNav;
}) {
  const { data: full, isLoading, isError, error } = useHost(host.id ?? "");
  const h = (full ?? host) as HostWithDetails;
  // A retired host is history: it is shown, never changed. Until the detail
  // has loaded nothing says whether the host is retired, so nothing may
  // change it either.
  const retiredAt = h.retired_at || undefined;
  const isHistorical = retiredAt !== undefined;
  const readOnly = isHistorical || !full || isError;
  const currentHostId =
    h.current_host_id && UUID_RE.test(h.current_host_id) && h.current_host_id !== host.id
      ? h.current_host_id
      : undefined;
  // Reference time for certificate urgency, refreshed every minute.
  const now = useNow();
  const bannerExpansion = useBannerExpansion();
  const hostPath = `/hosts/${host.id ?? "x"}`;
  const canEditHost = useCan("PUT", hostPath) && !readOnly;
  const canDeleteHost = useCan("DELETE", hostPath) && !readOnly;
  const canEditTags = useCan("PUT", `${hostPath}/tags`) && !readOnly;
  const canAddToGroup = useCan("POST", "/groups/x/hosts") && !readOnly;
  // Alert rules carry channel URLs: only admin may read them.
  const canSeeAlerts = useCan("GET", `${hostPath}/alerts`);
  const canScan = useCan("POST", "/scans") && !readOnly;
  const canSmartScan = useCan("POST", `/smart-scan${hostPath}/trigger`) && !readOnly;

  // Active detail tab. "interfaces" is only shown when SNMP interface data is
  // present; "identity" is always available.
  const [detailTab, setDetailTab] = useState<
    "overview" | "identity" | "interfaces" | "alerts"
  >("overview");
  // Controls the inline chevron panel on the Overview tab's Identity row.
  const [identityExpanded, setIdentityExpanded] = useState(false);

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

  async function setScheduledExclusion(excluded: boolean) {
    try {
      await updateHost({
        hostId: h.id ?? "",
        body: { exclude_scheduled_scans: excluded },
      });
      toast.success(excluded ? "Excluded from scheduled scans." : "Scheduled exclusion removed.");
    } catch {
      toast.error("Failed to update scheduled scan exclusion.");
    }
  }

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
  // Tie host-specific dialogs to this panel's ID and retire them with it.
  const [scanTarget, setScanTarget] = useState<string | null>(null);
  const [dockedScan, setDockedScan] = useState<string | null>(null);
  const [showSmartScanPreview, setShowSmartScanPreview] = useState(false);
  const { data: smartScanStage, isLoading: smartScanStageLoading } =
    useSmartScanStage(canSmartScan && showSmartScanPreview ? (h.id ?? "") : "");
  const { mutateAsync: triggerSmartScan, isPending: isSmartScanPending } =
    useTriggerSmartScan();

  const hasPendingScan = (hostScansData?.data ?? []).some(
    (s) => s.status === "pending" || s.status === "running",
  );
  useHostScanRefresh(host.id ?? "", hasPendingScan);

  async function handleSmartScanConfirm() {
    try {
      const result = await triggerSmartScan(h.id ?? "");
      setShowSmartScanPreview(false);
      const typed = result as TriggerHostResponse;
      if (!typed.queued) {
        toast.success("No scan needed — host knowledge is sufficient.");
      } else {
        toast.success("Smart Scan queued.");
        if (typed.scan_id) setDockedScan(typed.scan_id);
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
    // Child sections check their own permissions with useCan; the scope
    // turns every write off for them too.
    <ReadOnlyScope key={isHistorical ? "historical" : "current"} readOnly={readOnly}>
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
            {isHistorical ? (
              <span className="self-start inline-flex items-center gap-1 rounded-full border border-warning/30 bg-warning/10 px-2 py-0.5 text-[11px] font-medium text-warning">
                <History className="h-3 w-3" aria-hidden="true" />
                Historical
              </span>
            ) : (
              <StatusBadge status={h.status ?? "unknown"} />
            )}
          </div>
          <div className="flex items-center gap-1 shrink-0">
            {listNav && (
              <>
                <span className="mr-1 text-xs text-text-muted tabular-nums">{listNav.position}</span>
                <button
                  type="button"
                  onClick={listNav.onPrev}
                  disabled={!listNav.onPrev}
                  aria-label="Previous host"
                  className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors disabled:opacity-40 disabled:pointer-events-none"
                >
                  <ChevronLeft className="h-4 w-4" />
                </button>
                <button
                  type="button"
                  onClick={listNav.onNext}
                  disabled={!listNav.onNext}
                  aria-label="Next host"
                  className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors disabled:opacity-40 disabled:pointer-events-none"
                >
                  <ChevronRight className="h-4 w-4" />
                </button>
              </>
            )}
            <button
              type="button"
              onClick={onClose}
              aria-label="Close panel"
              className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        {retiredAt && (
          <HistoricalNotice retiredAt={retiredAt} currentHostId={currentHostId} />
        )}

        {!host.ip_address && !full ? (
          <p role="status" className="p-5 text-sm text-text-secondary">
            {isLoading ? "Loading host details…" : isNotFound(error)
              ? "This host no longer exists."
              : "Failed to load host details."}
          </p>
        ) : <>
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
              ...(canSeeAlerts ? (["alerts"] as const) : []),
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

          {certPort && full && !h.certificates?.some((cert) => cert.port === certPort) && (
            <p role="status" className="text-sm text-text-secondary">
              No certificate is currently recorded for port {certPort}.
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
                evidence={h.device_type_evidence}
              />
            )}
          </section>

          {/* Operating system */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3 flex items-center gap-1.5">
              <Monitor className="h-3.5 w-3.5 text-text-muted" />
              Operating system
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
              <OSEditor
                key={`${h.os_family}|${h.os_name}|${h.os_version_detail}|${h.os_source}`}
                hostId={h.id ?? ""}
                family={h.os_family}
                name={h.os_name}
                version={h.os_version_detail}
                source={h.os_source}
                confidence={h.os_confidence}
                detected={h.os_detected}
              />
            )}
          </section>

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
                  {canEditHost ? (
                    <InlineEditText
                      value={h.hostname ?? ""}
                      placeholder="—"
                      onSave={async (value) => {
                        await updateHost({ hostId: h.id ?? "", body: { hostname: value } });
                        toast.success("Hostname updated.");
                      }}
                      disabled={isUpdatingHost}
                    />
                  ) : (
                    <span className="text-text-secondary break-all">{h.hostname || "—"}</span>
                  )}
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
                  label={isHistorical ? "Last recorded status" : "Status"}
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
                {h.automatic_tags?.map((tag) => (
                  <button key={tag} type="button"
                    className="rounded-full border border-warning/20 bg-warning/10 px-2 py-0.5 text-xs text-warning"
                    title="Automatic · at least 100 ms/port and 10 s total. Click to filter."
                    onClick={() => { onClose(); onTagFilter(tag); }}
                  >
                    {tag}
                  </button>
                ))}
                {canEditTags ? (
                  <TagInput
                    tags={displayTags}
                    allTags={allTags}
                    onChange={(tags) => void handleTagsChange(tags)}
                  />
                ) : !displayTags.length && h.automatic_tags?.length ? null : displayTags.length === 0 ? (
                  <p className="text-xs text-text-muted">No tags.</p>
                ) : (
                  <TagInput tags={displayTags} onChange={() => {}} disabled />
                )}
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

          {!isLoading && !isHistorical && (canEditHost || h.exclude_scheduled_scans) && (
            <section className="space-y-1 text-xs">
              {canEditHost ? (
                <label className="flex items-center gap-2 font-medium text-text-primary">
                  <input
                    type="checkbox"
                    checked={h.exclude_scheduled_scans ?? false}
                    disabled={isUpdatingHost}
                    className="accent-accent"
                    onChange={(event) => void setScheduledExclusion(event.target.checked)}
                  />
                  Exclude from scheduled scans
                </label>
              ) : (
                <p className="font-medium text-text-primary">Excluded from scheduled scans</p>
              )}
              <p className="text-text-muted">
                Includes scheduled Smart scans. Manual scans and discovery are unchanged.
              </p>
            </section>
          )}

          {/* Notes */}
          <section data-testid="notes-section">
            <h3 className="text-xs font-medium text-text-primary mb-3">
              Notes
            </h3>
            {isLoading ? (
              <Skeleton className="h-10 w-full rounded" />
            ) : !canEditHost ? (
              <p className={cn("text-xs whitespace-pre-wrap break-words", h.notes ? "text-text-secondary" : "text-text-muted italic")}>
                {h.notes || "No notes."}
              </p>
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
              {canAddToGroup && availableGroups.length > 0 && (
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
                <MetaRow label="Last measured" value={formatScanTime(h.scan_duration_ms, h.scan_port_count)} />
                {h.scan_port_count != null && <MetaRow label="Ports scanned" value={h.scan_port_count} />}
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
                        <HostSpeed ms={h.response_time_avg_ms} />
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

          <PortsAndServicesSection
            host={h}
            isLoading={isLoading}
            certPort={certPort}
            now={now}
            expansion={bannerExpansion}
          />

          <SNMPSection
            host={h}
            onShowInterfaces={() => setDetailTab("interfaces")}
          />

          <ObservationsSection key={host.id} hostId={host.id ?? ""} />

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
                          aria-label={`Select scan ${scan.name || scanId}`}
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
                        <div className="min-w-0">
                          <Link
                            to="/scans"
                            search={{ scan: scanId }}
                            className="block text-xs text-text-primary hover:underline truncate"
                          >
                            {scan.name || "Unnamed scan"}
                          </Link>
                          <span className="block text-[11px] text-text-muted truncate">
                            {[scan.scan_type, scan.ports_scanned ?? scan.ports]
                              .filter(Boolean)
                              .join(" · ")}
                          </span>
                          <span
                            className="block text-[11px] font-mono text-text-muted truncate"
                            title={(scan.targets as string[] | undefined)?.join(", ")}
                          >
                            {formatTargets(scan.targets as string[] | undefined)}
                          </span>
                          <span className="block text-[11px] text-text-secondary tabular-nums">
                            Host time {formatScanTime(scan.host_duration_ms, scan.host_port_count)}
                          </span>
                        </div>
                      </div>
                      <span className="text-xs text-text-muted whitespace-nowrap shrink-0">
                        {scan.started_at || scan.created_at
                          ? formatRelativeTime(
                              (scan.started_at ?? scan.created_at) as string,
                            )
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
              {host.id && (
                // Keyed so the page and open state reset when the host changes.
                <Fragment key={host.id}>
                  <AddressCandidatesSection hostId={host.id} />
                  <AddressDecisionHistory hostId={host.id} />
                  <IdentityMatchesSection hostId={host.id} />
                  <IdentityDecisionHistory hostId={host.id} />
                </Fragment>
              )}
            </section>
          )}

          {detailTab === "interfaces" && <InterfacesSection host={h} />}

          {/* Alerts tab */}
          {detailTab === "alerts" && canSeeAlerts && (
            <AlertsSection hostID={h.id ?? ""} />
          )}
        </div>

        {/* Footer */}
        {(canScan || canSmartScan || canDeleteHost) && <div className="px-5 py-3 border-t border-border shrink-0 space-y-2">
          {(canScan || canSmartScan) && <div className="flex gap-2">
            {canScan && <Button
              icon={<ScanLine className="h-3.5 w-3.5" />}
              // Keep the panel open: the scan opens beside it once started.
              onClick={() => setScanTarget(h.ip_address ?? "")}
              className="flex-1 justify-center"
            >
              Scan
            </Button>}
            {canSmartScan && <Button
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
            </Button>}
          </div>}

          {deleteError && (
            <p className="text-[11px] text-danger">{deleteError}</p>
          )}

          {!canDeleteHost ? null : !showDeleteConfirm ? (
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
        </div>}
        </>}
      </div>

      {canScan && dockedScan && (
        <HostScanPanel
          key={dockedScan}
          scanId={dockedScan}
          onClose={() => setDockedScan(null)}
          onScanAgain={(targets) => setScanTarget(targets.join(", "))}
        />
      )}
      {canScan && scanTarget !== null && (
        <RunScanModal
          initialTarget={scanTarget}
          onClose={() => setScanTarget(null)}
          onSubmitted={(scanId, started) => {
            if (scanId && started) setDockedScan(scanId);
          }}
        />
      )}
      {canSmartScan && showSmartScanPreview && smartScanStage && (
        <HostSmartScanPreviewModal
          hostIp={h.ip_address ?? ""}
          stage={smartScanStage}
          isPending={isSmartScanPending}
          onConfirm={() => void handleSmartScanConfirm()}
          onClose={() => setShowSmartScanPreview(false)}
        />
      )}
    </ReadOnlyScope>
  );
}
