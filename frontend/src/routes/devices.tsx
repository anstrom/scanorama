import { X, Cpu, Wifi, Tag, Pencil, Trash2, Link2Off, GitMerge } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { DeviceObservationHistory } from "./device-observation-history";
import { DeviceServiceHistory } from "./device-service-history";
import { DeviceAddressHistory } from "./device-address-history";
import { useState } from "react";
import { Button } from "../components/button";
import { StatusBadge, Skeleton } from "../components";
import { DeviceTypeBadge } from "../components/device-type-badge";
import { deviceTypeForHosts } from "../lib/device-types";
import { DeviceSettingsDialog } from "./device-settings";
import { DeviceMergeDialog, MergeDeviceButton } from "./device-merge";
import { formatRelativeTime } from "../lib/utils";
import { useToast } from "../components/toast-provider";
import { getErrorMessage } from "../api/errors";
import { useCan } from "../lib/permissions";
import {
  useDevice,
  useDeleteDevice,
  useDetachHost,
} from "../api/hooks/use-devices";

// ── Source badge ──────────────────────────────────────────────────────────────

const SOURCE_LABEL: Record<string, string> = {
  mdns: "mDNS",
  dns: "DNS",
  snmp: "SNMP",
  netbios: "NetBIOS",
  user: "User",
};

function SourceBadge({ source }: { source: string }) {
  return (
    <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium bg-surface-raised text-text-muted border border-border/60">
      {SOURCE_LABEL[source] ?? source}
    </span>
  );
}

// ── Merged notice ─────────────────────────────────────────────────────────────

// A merged-away device keeps its record for history, but every write goes to
// the device it was merged into.
function MergedNotice({ successorId }: { successorId: string }) {
  return (
    <div
      role="note"
      aria-label="Merged device"
      className="flex items-start gap-2 rounded border border-border bg-surface-raised p-3 text-xs text-text-secondary"
    >
      <GitMerge aria-hidden="true" className="h-3.5 w-3.5 mt-0.5 shrink-0 text-text-muted" />
      <p className="[overflow-wrap:anywhere]">
        This device was merged into{" "}
        <Link
          to="/devices/$id"
          params={{ id: successorId }}
          className="font-mono text-accent hover:underline"
        >
          {successorId}
        </Link>
        . Its record is read-only and its history is kept below.
      </p>
    </div>
  );
}

// ── Device detail page ────────────────────────────────────────────────────────

interface DeviceDetailPageProps {
  id: string;
  onClose?: () => void;
}

export function DeviceDetailPage({ id: routeId, onClose }: DeviceDetailPageProps) {
  // The API returns lowercase UUIDs, including the original IDs on history rows.
  const id = routeId.toLowerCase();
  const { toast } = useToast();
  const [editing, setEditing] = useState<string>();
  const [merging, setMerging] = useState<string>();
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [confirmDetachId, setConfirmDetachId] = useState<string>();

  const { data: device, isLoading, isError } = useDevice(id);
  const { mutateAsync: deleteDevice, isPending: isDeleting } = useDeleteDevice();
  const { mutateAsync: detachHost, isPending: isDetaching } = useDetachHost();
  const canEdit = useCan("PUT", `/devices/${id}`);
  const canDelete = useCan("DELETE", `/devices/${id}`);
  const canDetach = useCan("DELETE", `/devices/${id}/hosts/x`);
  const canMerge = useCan("POST", `/devices/${id}/merge/x`);

  async function handleDelete() {
    try {
      await deleteDevice(id);
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to delete device."));
      setShowDeleteConfirm(false);
      return;
    }
    toast.success("Device deleted.");
    onClose?.();
  }

  async function handleDetach(hostId: string) {
    try {
      await detachHost({ deviceId: id, hostId });
      toast.success("Host detached.");
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to detach host."));
    }
    setConfirmDetachId(undefined);
  }

  if (isLoading) {
    return (
      <div className="space-y-6 p-6">
        <Skeleton className="h-5 w-48" />
        <div className="space-y-2">
          {Array.from({ length: 3 }).map((_, i) => (
            <Skeleton key={i} className="h-4 w-full" />
          ))}
        </div>
      </div>
    );
  }

  if (isError || !device) {
    return (
      <div className="p-6 text-sm text-text-muted">
        Failed to load device.
      </div>
    );
  }

  const successorId = device.merged_into_device_id?.toLowerCase();
  // Writes to an absorbed device are rejected; a device that holds merged
  // history can be edited but not deleted, so that history is not lost.
  const writable = !successorId;
  const mayEdit = canEdit && writable;
  const mayDetach = canDetach && writable;
  const mayMerge = canMerge && writable;
  const mayDelete = canDelete && writable && !device.holds_merged_history;

  const knownMacs = device.known_macs ?? [];
  const knownNames = device.known_names ?? [];
  const hosts = device.hosts ?? [];
  const deviceType = device.manual_device_type
    ? { type: device.manual_device_type, source: "manual" }
    : deviceTypeForHosts(hosts);

  return (
    <>
      <div className="space-y-6">
        {/* Header */}
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-center gap-2 min-w-0">
            <Cpu className="h-4 w-4 text-text-muted shrink-0" />
            <h1 className="text-sm font-semibold text-text-primary truncate">{device.name}</h1>
            <DeviceTypeBadge type={deviceType.type} source={deviceType.source} />
          </div>
          <div className="flex items-center gap-1.5 shrink-0">
            {mayMerge && <MergeDeviceButton onReview={() => setMerging(id)} />}
            {mayEdit && (
              <button
                type="button"
                aria-label="Edit device"
                onClick={() => setEditing(id)}
                className="p-1.5 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
              >
                <Pencil className="h-3.5 w-3.5" />
              </button>
            )}
            {onClose && (
              <button
                type="button"
                aria-label="Close"
                onClick={onClose}
                className="p-1.5 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
        </div>

        {successorId && <MergedNotice successorId={successorId} />}

        {/* Meta */}
        <div className="space-y-1.5 text-xs">
          <div className="flex gap-2">
            <span className="text-text-muted w-24 shrink-0">Created</span>
            <span className="text-text-secondary">{formatRelativeTime(device.created_at ?? "")}</span>
          </div>
          <div className="flex gap-2">
            <span className="text-text-muted w-24 shrink-0">Updated</span>
            <span className="text-text-secondary">{formatRelativeTime(device.updated_at ?? "")}</span>
          </div>
          {device.manual_device_type_reason && (
            <p className="break-words">Type reason · {device.manual_device_type_reason}</p>
          )}
          {device.manual_os_family && (
            <p className="break-words">Device OS · {[device.manual_os_family, device.manual_os_name,
              device.manual_os_version].filter(Boolean).join(" · ")}</p>
          )}
          {device.manual_os_reason && <p className="break-words">OS reason · {device.manual_os_reason}</p>}
          {!!device.tags?.length && (
            <ul aria-label="Device tags" className="flex flex-wrap gap-1 pt-1">
              {device.tags.map(tag => (
                <li key={tag} className="rounded bg-accent/10 text-accent px-1.5 py-0.5 break-all">{tag}</li>
              ))}
            </ul>
          )}
          {device.notes && (
            <p className="text-text-secondary pt-1 whitespace-pre-wrap break-words">{device.notes}</p>
          )}
        </div>

        {/* Attached hosts */}
        <section>
          <h2 className="text-xs font-medium text-text-primary mb-2">Attached Hosts</h2>
          {hosts.length === 0 ? (
            <p className="text-xs text-text-muted">No hosts attached.</p>
          ) : (
            <div className="space-y-0.5">
              {hosts.map((h) => {
                const address = h.stored_ip ?? h.ip_address;
                const hostId = h.id;
                return (
                  <div key={h.id} className="py-1.5 border-b border-border/40 last:border-0">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2 min-w-0">
                        {hostId ? (
                          <Link
                            to="/hosts"
                            search={{ hostId }}
                            className="font-mono text-xs text-accent hover:underline shrink-0"
                          >
                            {address}
                          </Link>
                        ) : (
                          <span className="font-mono text-xs text-text-primary shrink-0">{address}</span>
                        )}
                        {h.hostname && (
                          <span className="text-xs text-text-muted truncate">{h.hostname}</span>
                        )}
                      </div>
                      <div className="flex items-center gap-2 shrink-0">
                        <DeviceTypeBadge type={h.device_type} source={h.device_type_source} />
                        <StatusBadge status={h.status ?? "unknown"} />
                        {mayDetach && hostId && confirmDetachId !== hostId && (
                          <button
                            type="button"
                            title="Detach address" aria-label={`Detach ${address}`}
                            onClick={() => setConfirmDetachId(hostId)}
                            disabled={isDetaching}
                            className="p-0.5 rounded text-text-muted hover:text-danger hover:bg-danger/10 transition-colors"
                          >
                            <Link2Off className="h-3 w-3" />
                          </button>
                        )}
                      </div>
                    </div>
                    {(h.mac_address || h.vendor) && (
                      <p className="mt-0.5 text-[10px] text-text-muted">
                        {h.mac_address && <>Reported MAC <span className="font-mono">{h.mac_address}</span></>}
                        {h.mac_address && h.vendor && " · "}
                        {h.vendor}
                      </p>
                    )}
                    {mayDetach && hostId && confirmDetachId === hostId && (
                      <div className="mt-1 flex flex-wrap items-center gap-2">
                        <span className="text-xs text-text-muted">Detach {address} from this device? It will stay unassigned.</span>
                        <Button
                          variant="danger"
                          onClick={() => void handleDetach(hostId)}
                          loading={isDetaching}
                          className="text-xs h-6 px-2"
                        >
                          Confirm
                        </Button>
                        <Button
                          variant="secondary"
                          onClick={() => setConfirmDetachId(undefined)}
                          className="text-xs h-6 px-2"
                        >
                          Cancel
                        </Button>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}
          {mayDetach && hosts.length > 0 && (
            <p className="mt-2 text-[10px] text-text-muted">
              To move an address to another device or split it off, use IP assignment history below.
            </p>
          )}
        </section>

        {/* Known MACs */}
        {knownMacs.length > 0 && (
          <section>
            <h2 className="text-xs font-medium text-text-primary flex items-center gap-1.5 mb-2">
              <Wifi className="h-3.5 w-3.5 text-text-muted" />
              Known MACs
            </h2>
            <div className="space-y-1">
              {knownMacs.map((m) => (
                <div key={m.id} className="flex items-center justify-between gap-2 py-1 border-b border-border/40 last:border-0">
                  <span className="font-mono text-xs text-text-primary">{m.mac_address}</span>
                  <span className="text-[10px] text-text-muted whitespace-nowrap">
                    last seen {formatRelativeTime(m.last_seen ?? "")}
                  </span>
                </div>
              ))}
            </div>
          </section>
        )}

        {/* Known Names */}
        {knownNames.length > 0 && (
          <section>
            <h2 className="text-xs font-medium text-text-primary flex items-center gap-1.5 mb-2">
              <Tag className="h-3.5 w-3.5 text-text-muted" />
              Known Names
            </h2>
            <div className="space-y-1">
              {knownNames.map((n) => (
                <div key={n.id} className="flex items-center justify-between gap-2 py-1 border-b border-border/40 last:border-0">
                  <span className="text-xs text-text-primary truncate">{n.name}</span>
                  <SourceBadge source={n.source ?? ""} />
                </div>
              ))}
            </div>
          </section>
        )}

        <DeviceAddressHistory
          key={`assignments-${id}`}
          id={id}
          name={device.name || undefined}
          readOnly={!writable}
        />
        <DeviceObservationHistory key={`observations-${id}`} id={id} />
        <DeviceServiceHistory key={`services-${id}`} id={id} />

        {/* Delete */}
        {canDelete && writable && device.holds_merged_history && (
          <p className="pt-2 border-t border-border text-xs text-text-muted">
            This device holds history merged from other devices, so it cannot be deleted.
          </p>
        )}
        {mayDelete && <div className="pt-2 border-t border-border">
          {!showDeleteConfirm ? (
            <button
              type="button"
              onClick={() => setShowDeleteConfirm(true)}
              className="flex items-center gap-1.5 text-xs text-text-muted hover:text-danger transition-colors"
            >
              <Trash2 className="h-3 w-3" />
              Delete device
            </button>
          ) : (
            <div className="flex items-center gap-2">
              <span className="text-xs text-text-muted">Delete this device?</span>
              <Button variant="danger" onClick={() => void handleDelete()} loading={isDeleting} className="text-xs h-6 px-2">
                Confirm
              </Button>
              <Button variant="secondary" onClick={() => setShowDeleteConfirm(false)} className="text-xs h-6 px-2">
                Cancel
              </Button>
            </div>
          )}
        </div>}
      </div>

      {mayEdit && editing === id && (
        <DeviceSettingsDialog
          id={id}
          device={device}
          onClose={() => setEditing(undefined)}
        />
      )}
      {mayMerge && merging === id && (
        <DeviceMergeDialog
          deviceId={id}
          deviceName={device.name ?? ""}
          onClose={() => setMerging(undefined)}
        />
      )}
    </>
  );
}
