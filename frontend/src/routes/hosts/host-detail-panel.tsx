import { formatScanTime } from "../../lib/scan-time";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { HostSpeed } from "./host-speed";
import { useNow } from "../../lib/certificate-urgency";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { getErrorMessage, isNotFound } from "../../api/errors";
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
  Loader2,
  Zap,
} from "lucide-react";
import { Button } from "../../components/button";
import { HostIdentityPanel } from "../../components/host-identity-panel";
import { HostDNSZoneRecords } from "../../components/host-dns-zone-records";
import { identitySourceLabel } from "../../lib/identity-sources";
import {
  useHost,
  useHostScans,
  useUpdateHost,
  useDeleteHost,
} from "../../api/hooks/use-hosts";
import { useHostNetworks } from "../../api/hooks/use-host-networks";
import { useHostDuplicates } from "../../api/hooks/use-host-dhcp-identity";
import { useToast } from "../../components/toast-provider";
import { StatusBadge, Skeleton } from "../../components";
import { formatRelativeTime, shownPageCount } from "../../lib/utils";
import { usePageClamp } from "../../hooks/use-page-clamp";
import { cn, formatTargets } from "../../lib/utils";
import { useCan } from "../../lib/permissions";
import { TagInput } from "../../components/tag-input";
import { useUpdateHostTags } from "../../api/hooks/use-tags";
import { useAddHostsToGroup } from "../../api/hooks/use-groups";
import { useTriggerSmartScan } from "../../api/hooks/use-smart-scan";
import { HostSmartScanPreviewModal } from "../../components/smart-scan-preview-modal";
import { useHostScanRefresh } from "../../hooks/use-host-scan-refresh";
import { useHostSmartScanPreview } from "../../hooks/use-smart-scan-preview";
import { InlineEditText } from "../../components/inline-edit-text";
import { DeviceTypeEditor } from "../../components/device-type-editor";
import { ProductsSection } from "./products-section";
import { OSEditor } from "../../components/os-editor";
import { PlatformHints } from "./platform-hints";
import { HardwareSection } from "./hardware-section";
import type { HostResponse, HostWithDetails } from "./types";
import { AlertsSection } from "./alerts-section";
import { DeviceSection } from "./device-section";
import { DuplicatesSection } from "./duplicates-section";
import { IPHistorySection } from "./ip-history-section";
import { MACConflictsSection } from "./mac-conflicts-section";
import { VIPSection } from "./vip-section";
import { ScheduledExclusionSection } from "./scheduled-exclusion-section";
import { AutomaticScanningSection } from "./automatic-scanning-section";
import { HostNotesSection } from "./host-notes-section";
import { MDNSServices } from "./mdns-services";
import { MetaRow } from "./meta-row";
import { PortsAndServicesSection } from "./services-section";
import { InterfacesSection, SNMPSection } from "./snmp-section";
import { useBannerExpansion } from "./use-banner-expansion";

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
  onScan,
  onScanStarted,
  allTags,
  onTagFilter,
  allGroups,
  listNav,
}: {
  certPort?: number;
  host: HostResponse;
  onClose: () => void;
  onScan: (ip: string) => void;
  /** A smart scan was queued for this host; receives the new scan ID. */
  onScanStarted?: (scanId: string) => void;
  allTags: string[];
  onTagFilter: (tag: string) => void;
  allGroups: Array<{ id: string; name: string; color?: string }>;
  /** Steps through the hosts of the list the panel was opened from. */
  listNav?: HostListNav;
}) {
  const { data: full, isLoading, isError, error } = useHost(host.id ?? "");
  const h = (full ?? host) as HostWithDetails;
  // Reference time for certificate urgency, refreshed every minute.
  const now = useNow();
  const bannerExpansion = useBannerExpansion();
  const hostPath = `/hosts/${host.id ?? "x"}`;
  const canEditHost = useCan("PUT", hostPath);
  const canDeleteHost = useCan("DELETE", hostPath);
  const canEditTags = useCan("PUT", `${hostPath}/tags`);
  const canAddToGroup = useCan("POST", "/groups/x/hosts");
  // Alert rules carry channel URLs: only admin may read them.
  const canSeeAlerts = useCan("GET", `${hostPath}/alerts`);
  const canScan = useCan("POST", "/scans") && !h.ip_vacated;
  const canSmartScan = useCan("POST", `/smart-scan${hostPath}/trigger`) && !h.ip_vacated;
  const { data: duplicates = [] } = useHostDuplicates(host.id ?? "");

  // Active detail tab. "interfaces" is only shown when SNMP interface data is
  // present; "identity" is always available.
  const [detailTab, setDetailTab] = useState<
    "overview" | "identity" | "interfaces" | "alerts"
  >("overview");
  // Controls the inline chevron panel on the Overview tab's Identity row.
  const [identityExpanded, setIdentityExpanded] = useState(false);

  // Tags
  const { mutateAsync: updateTags, savingTags } = useUpdateHostTags(host.id ?? "");
  const displayTags = savingTags ?? h.tags ?? [];

  // Groups
  const { mutateAsync: addToGroup, isPending: isAddingToGroup } = useAddHostsToGroup();
  const [addGroupOpen, setAddGroupOpen] = useState(false);
  const hostGroupIds = new Set((h.groups ?? []).map((g) => g.id));
  const availableGroups = allGroups.filter((g) => !hostGroupIds.has(g.id));

  async function handleTagsChange(tags: string[]) {
    try {
      await updateTags(tags);
    } catch (err) {
      toast.error(`Failed to update tags: ${getErrorMessage(err)}`);
      throw err; // TagInput shows the reason and restores the refused tag.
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

  const dismissProps = useDialogDismiss(onClose, { trapFocus: false });

  // Delete
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  async function setVIP(isVIP: boolean) {
    try {
      await updateHost({ hostId: h.id ?? "", body: { is_vip: isVIP } });
      toast.success(isVIP ? "Marked as a floating VIP." : "VIP flag removed.");
    } catch {
      toast.error("Failed to update the VIP flag.");
    }
  }

  async function setScanningPaused(paused: boolean) {
    try {
      await updateHost({ hostId: h.id ?? "", body: { active: !paused } });
      toast.success(paused ? "Automatic scanning paused." : "Automatic scanning resumed.");
    } catch {
      toast.error("Failed to update automatic scanning.");
    }
  }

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
  const hostEditProps = { canEdit: canEditHost, disabled: isUpdatingHost };
  const { mutateAsync: deleteHost, isPending: isDeletingHost } =
    useDeleteHost();
  const {
    data: hostScansData,
    isLoading: hostScansLoading,
    isError: hostScansError,
    isFetching: hostScansFetching,
  } = useHostScans(host.id ?? "", {
    page: scanHistoryPage,
    page_size: SCAN_HISTORY_PAGE_SIZE,
  });
  usePageClamp(scanHistoryPage, setScanHistoryPage, {
    data: hostScansData,
    isFetching: hostScansFetching,
  });
  const scanHistoryPages = shownPageCount(
    scanHistoryPage,
    hostScansData?.pagination?.total_pages ?? 1,
    hostScansError,
  );
  const { data: memberships } = useHostNetworks(host.id ?? "");

  // Smart Scan
  const smartScan = useHostSmartScanPreview(h.id);
  const { mutateAsync: triggerSmartScan, isPending: isSmartScanPending } =
    useTriggerSmartScan();

  // Pending scans are on the newest page, whichever page is shown. On page 1
  // this is the query above, so it costs no extra request.
  const { data: newestScansData } = useHostScans(host.id ?? "", {
    page: 1,
    page_size: SCAN_HISTORY_PAGE_SIZE,
  });
  const hasPendingScan = (newestScansData?.data ?? []).some(
    (s) => s.status === "pending" || s.status === "running",
  );
  useHostScanRefresh(host.id ?? "", hasPendingScan);

  async function handleSmartScanConfirm() {
    try {
      const result = await triggerSmartScan(h.id ?? "");
      smartScan.closePreview();
      if (!result.queued) {
        toast.success("No scan needed — host knowledge is sufficient.");
      } else {
        toast.success("Smart Scan queued.");
        if (result.scan_id) onScanStarted?.(result.scan_id);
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
        {...dismissProps}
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
            <div className="flex items-center gap-1.5 flex-wrap">
              <StatusBadge status={h.status ?? "unknown"} />
              {h.is_vip && (
                <span className="rounded-full border border-accent/20 bg-accent/10 px-2 py-0.5 text-[11px] font-medium text-accent">
                  VIP
                </span>
              )}
              {h.ip_vacated && (
                <span className="inline-flex items-center rounded-full border border-warning/30 bg-warning/10 px-2 py-0.5 text-[11px] font-medium text-warning">
                  IP vacated
                </span>
              )}
            </div>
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
              {tab === "identity" && duplicates.length > 0 && (
                <span className="ml-1.5 inline-flex items-center rounded-full bg-accent/15 px-1.5 text-[10px] font-semibold text-accent">
                  {duplicates.length}
                </span>
              )}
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

          {!h.is_vip && h.vip_hint && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded border border-accent/20 bg-accent/5 p-3 text-xs">
              <p className="text-text-secondary">
                <span className="font-medium text-text-primary">Possible floating VIP</span>
                {" · "}{h.vip_hint}
              </p>
              {canEditHost && (
                <Button variant="secondary" disabled={isUpdatingHost} onClick={() => void setVIP(true)}>
                  Mark as VIP
                </Button>
              )}
            </div>
          )}

          {h.id && !h.is_vip && (
            <MACConflictsSection
              key={`conflicts-${h.id}`}
              hostId={h.id}
              ipAddress={h.ip_address}
              storedMac={h.mac_address}
            />
          )}

          {/* Device type */}
          <section>
            <h3 className="text-xs font-medium text-text-primary mb-3">Device type</h3>
            {isLoading ? (
              <Skeleton className="h-6 w-40" />
            ) : (
              <DeviceTypeEditor
                key={h.id} // a draft belongs to one host
                hostId={h.id ?? ""}
                type={h.device_type}
                source={h.device_type_source}
                confidence={h.device_type_confidence}
                evidence={h.device_type_evidence}
                reason={h.device_type_reason}
                readOnly={!full} // a list row carries no reason
              />
            )}
          </section>

          <PlatformHints host={h} />
          <HardwareSection host={h} loading={isLoading} canEdit={canEditHost && !!full} />

          {h.id && <ProductsSection hostId={h.id} host={h} />}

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
                key={`${h.id}|${h.os_family}|${h.os_name}|${h.os_version_detail}|${h.os_source}`}
                hostId={h.id ?? ""}
                family={h.os_family}
                name={h.os_name}
                version={h.os_version_detail}
                source={h.os_source}
                confidence={h.os_confidence}
                detected={h.os_detected}
                reason={h.os_reason}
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
                    ({identitySourceLabel(h.display_name_source)})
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
                      <span>
                        <span className="font-mono">{h.mac_address}</span>
                        {h.mac_source === "arp_router" && (
                          <span
                            className="ml-1.5 text-text-muted"
                            title="Read from the gateway's ARP table over SNMP"
                          >
                            (router ARP)
                          </span>
                        )}
                      </span>
                    ) : undefined
                  }
                />
                {h.mdns_model && <MetaRow label="Model" value={h.mdns_model} />}
                <MDNSServices host={h} />
                {(h.dns_zone_records?.length ?? 0) > 0 && (
                  <div className="flex gap-2 text-xs">
                    <span className="text-text-muted w-28 shrink-0">DNS names</span>
                    <div className="min-w-0">
                      <HostDNSZoneRecords records={h.dns_zone_records} />
                    </div>
                  </div>
                )}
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
                    saving={savingTags !== undefined}
                    onChange={handleTagsChange}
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

          {!isLoading && (
            <>
              <VIPSection host={h} {...hostEditProps} onChange={setVIP} />
              <AutomaticScanningSection
                paused={h.ignore_scanning ?? false}
                {...hostEditProps}
                onChange={setScanningPaused}
              />
              <ScheduledExclusionSection host={h} {...hostEditProps} onChange={setScheduledExclusion} />
            </>
          )}

          <HostNotesSection host={h} canEdit={canEditHost} isLoading={isLoading} />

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
                <MetaRow label="Scan time" value={formatScanTime(h.scan_duration_ms, h.scan_port_count)} />
                {h.scan_port_count != null && <MetaRow label="Ports scanned" value={h.scan_port_count} />}
                <p className="text-xs text-text-muted">
                  Scan time and port count use the latest measured scan without service detection.
                </p>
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

          {/* Scan History */}
          <section>
            <div className="flex items-center justify-between mb-3">
              <h3 className="text-xs font-medium text-text-primary">
                Scan History
              </h3>
              {selectedScanIds.length === 2 && (
                <Link
                  to="/scans/diff"
                  search={{ a: selectedScanIds[0], b: selectedScanIds[1], host_id: host.id }}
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
            ) : hostScansError && (hostScansData?.data ?? []).length === 0 ? (
              <p className="text-xs text-danger">Failed to load scan history.</p>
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
              scanHistoryPages > 1 && (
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
                    {scanHistoryPage} / {scanHistoryPages}
                  </span>
                  <button
                    type="button"
                    disabled={scanHistoryPage >= scanHistoryPages}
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
              {h.id && (
                <>
                  <MACConflictsSection
                    key={`id-conflicts-${h.id}`}
                    hostId={h.id}
                    ipAddress={h.ip_address}
                    storedMac={h.mac_address}
                  />
                  <IPHistorySection key={`ip-history-${h.id}`} hostId={h.id} />
                  <DuplicatesSection key={`duplicates-${h.id}`} hostId={h.id} />
                </>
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
              onClick={() => onScan(h.ip_address ?? "")}
              className="flex-1 justify-center"
            >
              Scan
            </Button>}
            {canSmartScan && <Button
              variant="secondary"
              icon={smartScan.isLoading
                ? <Loader2 className="h-3.5 w-3.5 animate-spin" />
                : <Zap className="h-3.5 w-3.5" />}
              onClick={() => void smartScan.requestPreview()}
              disabled={hasPendingScan}
              aria-busy={smartScan.isLoading}
              aria-disabled={smartScan.isLoading || hasPendingScan}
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

      {smartScan.preview && (
        <HostSmartScanPreviewModal
          hostIp={h.ip_address ?? ""}
          stage={smartScan.preview}
          isPending={isSmartScanPending}
          onConfirm={() => void handleSmartScanConfirm()}
          onClose={smartScan.closePreview}
        />
      )}
    </>
  );
}
