import { useState } from "react";
import { DetailDrawer } from "../../components/detail-drawer";
import { Network, Trash2, X, Pencil, Check, Ban, Play, Radar, Zap, Loader2 } from "lucide-react";
import { Button } from "../../components/button";
import {
  useEnableNetwork,
  useDisableNetwork,
  useDeleteNetwork,
  useStartNetworkDiscovery,
} from "../../api/hooks/use-networks";
import { EditNetworkModal } from "../../components/edit-network-modal";
import { ScanNetworkModal } from "../../components/scan-network-modal";
import { smartBatchMessage } from "../../components/scan-how";
import { useToast } from "../../components/toast-provider";
import { useTriggerSmartScanBatch } from "../../api/hooks/use-smart-scan";
import { BatchSmartScanPreviewModal } from "../../components/smart-scan-preview-modal";
import { useNetworkSmartScanPreview } from "../../hooks/use-smart-scan-preview";
import { useCan } from "../../lib/permissions";
import { formatRelativeTime, formatAbsoluteTime, cn } from "../../lib/utils";
import { DISCOVERY_METHOD_LABELS, type NetworkResponse } from "./constants";
import { ExclusionsSection } from "./exclusions-section";
import { NetworkDiscoveriesTab } from "./network-discoveries-tab";
import { NetworkSchedulesTab } from "./network-schedules-tab";
import { MetaRow, NetworkActiveBadge } from "./shared";

// ── Network detail panel ──────────────────────────────────────────────────────

type DetailTab = "overview" | "discoveries" | "schedules" | "exclusions";

interface DetailPanelProps {
  network: NetworkResponse;
  onClose: () => void;
}

export function NetworkDetailPanel({
  network: initialNetwork,
  onClose,
}: DetailPanelProps) {
  const [activeTab, setActiveTab] = useState<DetailTab>("overview");
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [showEditModal, setShowEditModal] = useState(false);
  const [showScanModal, setShowScanModal] = useState(false);

  const { toast } = useToast();

  const { mutateAsync: enableNetwork, isPending: isEnabling } =
    useEnableNetwork();
  const { mutateAsync: disableNetwork, isPending: isDisabling } =
    useDisableNetwork();
  const { mutateAsync: deleteNetwork, isPending: isDeleting } =
    useDeleteNetwork();
  const { mutateAsync: discoverNetwork, isPending: isDiscovering } =
    useStartNetworkDiscovery();
  const networkCidr = initialNetwork.cidr;
  const smartScan = useNetworkSmartScanPreview(networkCidr);
  const { mutateAsync: triggerBatch, isPending: isBatchPending } =
    useTriggerSmartScanBatch();

  async function handleSmartScanBatch() {
    try {
      const result = await triggerBatch({ network_cidr: networkCidr });
      smartScan.closePreview();
      toast.success(smartBatchMessage(result));
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : "Failed to queue Smart Scan batch.",
      );
    }
  }

  const isTogglingActive = isEnabling || isDisabling;
  const n = initialNetwork;
  const networkPath = `/networks/${n.id ?? ""}`;
  const canToggleActive = useCan("POST", `${networkPath}/enable`);
  const canEdit = useCan("PUT", networkPath);
  const canDelete = useCan("DELETE", networkPath);
  const canDiscover = useCan("POST", `${networkPath}/discover`);
  const canScan = useCan("POST", `${networkPath}/scan`);
  const canSmartScan = useCan("POST", "/smart-scan/trigger-batch");
  // The API refuses discovery on an inactive network and scans unless the
  // network is active with scanning enabled; disable the buttons to match.
  const discoveryAllowed = n.is_active ?? false;
  const scanAllowed = discoveryAllowed && (n.scan_enabled ?? true);

  async function handleToggleActive() {
    setActionError(null);
    try {
      if (n.is_active) {
        await disableNetwork(n.id ?? "");
        toast.success("Network disabled");
      } else {
        await enableNetwork(n.id ?? "");
        toast.success("Network enabled");
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Action failed.");
      setActionError(err instanceof Error ? err.message : "Action failed.");
    }
  }

  async function handleDelete() {
    setActionError(null);
    try {
      await deleteNetwork(n.id ?? "");
      toast.success("Network deleted");
      onClose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Action failed.");
      setActionError(err instanceof Error ? err.message : "Delete failed.");
      setShowDeleteConfirm(false);
    }
  }

  async function handleDiscover() {
    setActionError(null);
    try {
      await discoverNetwork(n.id ?? "");
      toast.success("Discovery job started");
      setActiveTab("discoveries");
    } catch (err) {
      const msg =
        err instanceof Error ? err.message : "Failed to start discovery.";
      toast.error(msg);
      setActionError(msg);
    }
  }

  const tabs: { id: DetailTab; label: string }[] = [
    { id: "overview", label: "Overview" },
    { id: "discoveries", label: "Discoveries" },
    { id: "schedules", label: "Schedules" },
    { id: "exclusions", label: "Exclusions" },
  ];

  return (
    <>
      <DetailDrawer label="Network details" onClose={onClose}>
        {/* Header */}
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-xs text-text-muted">Network</p>
            <p className="text-sm font-medium text-text-primary truncate">
              {n.name ?? "—"}
            </p>
            <p className="text-xs font-mono text-text-secondary">
              {n.cidr ?? "—"}
            </p>
            <NetworkActiveBadge active={n.is_active ?? false} />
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
        <div className="flex items-center gap-2 px-5 py-3 border-b border-border shrink-0 flex-wrap">
          {canToggleActive && (
            <Button
              variant="secondary"
              onClick={() => void handleToggleActive()}
              loading={isTogglingActive}
              className="text-xs h-7 px-3"
            >
              {n.is_active ? (
                <>
                  <Ban className="h-3 w-3 mr-1" /> Disable
                </>
              ) : (
                <>
                  <Check className="h-3 w-3 mr-1" /> Enable
                </>
              )}
            </Button>
          )}

          {canEdit && (
            <Button
              variant="secondary"
              onClick={() => setShowEditModal(true)}
              className="text-xs h-7 px-3"
            >
              <Pencil className="h-3 w-3 mr-1" />
              Edit
            </Button>
          )}

          {canDiscover && (
            <Button
              variant="secondary"
              onClick={() => void handleDiscover()}
              loading={isDiscovering}
              disabled={!discoveryAllowed}
              title={
                discoveryAllowed
                  ? undefined
                  : "Enable this network to run discovery"
              }
              className="text-xs h-7 px-3"
            >
              <Play className="h-3 w-3 mr-1" />
              Discover
            </Button>
          )}

          {canScan && (
            <Button
              variant="secondary"
              onClick={() => setShowScanModal(true)}
              disabled={!scanAllowed}
              title={
                scanAllowed
                  ? undefined
                  : "Enable this network and its scanning to scan hosts"
              }
              className="text-xs h-7 px-3"
            >
              <Radar className="h-3 w-3 mr-1" />
              Scan hosts
            </Button>
          )}

          {canSmartScan && (
            <Button
              variant="secondary"
              onClick={() => void smartScan.requestPreview()}
              disabled={!scanAllowed || !networkCidr}
              aria-busy={smartScan.isLoading}
              aria-disabled={smartScan.isLoading || !scanAllowed || !networkCidr}
              title={
                scanAllowed
                  ? "Queue the next recommended scan for all eligible hosts"
                  : "Enable this network and its scanning to use Smart Scan"
              }
              className="text-xs h-7 px-3"
            >
              {smartScan.isLoading
                ? <Loader2 className="h-3 w-3 mr-1 animate-spin" />
                : <Zap className="h-3 w-3 mr-1" />}
              Smart Scan
            </Button>
          )}

          {showDeleteConfirm ? (
            <div className="flex items-center gap-2 ml-auto">
              <span className="text-xs text-text-muted">
                Delete this network? Its schedules will be disabled and pending scans canceled. Scan history will be kept.
              </span>
              <button
                type="button"
                onClick={() => setShowDeleteConfirm(false)}
                className="text-xs text-text-muted hover:text-text-secondary"
              >
                Cancel
              </button>
              <Button
                variant="danger"
                onClick={() => void handleDelete()}
                loading={isDeleting}
                className="text-xs h-7 px-3"
              >
                Delete
              </Button>
            </div>
          ) : canDelete ? (
            <button
              type="button"
              onClick={() => setShowDeleteConfirm(true)}
              className="ml-auto flex items-center gap-1 text-xs text-text-muted hover:text-danger transition-colors"
            >
              <Trash2 className="h-3 w-3" />
              Delete
            </button>
          ) : null}

          {actionError && (
            <p className="w-full text-[11px] text-danger mt-0.5">
              {actionError}
            </p>
          )}
        </div>

        {/* Tab bar */}
        <div className="flex border-b border-border shrink-0">
          {tabs.map((tab) => (
            <button
              key={tab.id}
              type="button"
              onClick={() => setActiveTab(tab.id)}
              className={cn(
                "px-4 py-2.5 text-xs font-medium transition-colors border-b-2 -mb-px",
                activeTab === tab.id
                  ? "border-accent text-accent"
                  : "border-transparent text-text-muted hover:text-text-secondary",
              )}
            >
              {tab.label}
            </button>
          ))}
        </div>

        {/* Tab content */}
        <div className="flex-1 overflow-y-auto px-5 py-4">
          {activeTab === "overview" && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3 flex items-center gap-1.5">
                <Network className="h-3.5 w-3.5 text-text-muted" />
                Details
              </h3>
              <div className="space-y-2">
                <MetaRow label="ID" value={n.id} />
                <MetaRow label="Description" value={n.description} />
                <MetaRow
                  label="Discovery method"
                  value={
                    n.discovery_method
                      ? (DISCOVERY_METHOD_LABELS[n.discovery_method] ??
                        n.discovery_method)
                      : undefined
                  }
                />
                <MetaRow label="Gateway IP" value={n.gateway_ip} />
                <MetaRow
                  label="Scan enabled"
                  value={
                    n.scan_enabled != null
                      ? n.scan_enabled
                        ? "Yes"
                        : "No"
                      : undefined
                  }
                />
                <MetaRow
                  label="Total hosts"
                  value={
                    n.host_count != null ? String(n.host_count) : undefined
                  }
                />
                <MetaRow
                  label="Active hosts"
                  value={
                    n.active_host_count != null
                      ? String(n.active_host_count)
                      : undefined
                  }
                />
                <MetaRow
                  label="Last discovery"
                  value={
                    n.last_discovery
                      ? formatRelativeTime(n.last_discovery)
                      : undefined
                  }
                />
                <MetaRow
                  label="Last scan"
                  value={
                    n.last_scan ? formatRelativeTime(n.last_scan) : undefined
                  }
                />
                <MetaRow label="Created by" value={n.created_by} />
                <MetaRow
                  label="Created at"
                  value={
                    n.created_at ? formatAbsoluteTime(n.created_at) : undefined
                  }
                />
                <MetaRow
                  label="Updated at"
                  value={
                    n.updated_at ? formatAbsoluteTime(n.updated_at) : undefined
                  }
                />
              </div>
            </section>
          )}

          {activeTab === "discoveries" && n.id && (
            <NetworkDiscoveriesTab network={n} />
          )}

          {activeTab === "schedules" && n.id && (
            <NetworkSchedulesTab network={n} />
          )}

          {activeTab === "exclusions" && n.id && (
            <ExclusionsSection networkId={n.id} />
          )}
        </div>
      </DetailDrawer>

      {showEditModal && (
        <EditNetworkModal
          network={n}
          onClose={() => setShowEditModal(false)}
          onSaved={() => setShowEditModal(false)}
        />
      )}

      {showScanModal && (
        <ScanNetworkModal network={n} onClose={() => setShowScanModal(false)} />
      )}

      {smartScan.preview && (
        <BatchSmartScanPreviewModal
          networkName={n.name ?? n.cidr ?? "Network"}
          summary={smartScan.preview}
          networkCidr={networkCidr}
          isPending={isBatchPending}
          onConfirm={() => void handleSmartScanBatch()}
          onClose={smartScan.closePreview}
        />
      )}
    </>
  );
}
