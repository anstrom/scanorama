import { X, Cpu, Wifi, Tag, Pencil, Trash2, Link2Off } from "lucide-react";
import { DeviceObservationHistory } from "./device-observation-history";
import { DeviceServiceHistory } from "./device-service-history";
import { DeviceAddressHistory } from "./device-address-history";
import { useState } from "react";
import { Button } from "../components/button";
import { StatusBadge, Skeleton } from "../components";
import { DeviceTypeBadge } from "../components/device-type-badge";
import { deviceTypeForHosts } from "../lib/device-types";
import { DeviceSettingsDialog } from "./device-settings";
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
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);

  const { data: device, isLoading, isError } = useDevice(id);
  const { mutateAsync: deleteDevice, isPending: isDeleting } = useDeleteDevice();
  const { mutateAsync: detachHost, isPending: isDetaching } = useDetachHost();
  const canEdit = useCan("PUT", `/devices/${id}`);
  const canDelete = useCan("DELETE", `/devices/${id}`);
  const canDetach = useCan("DELETE", `/devices/${id}/hosts/x`);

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
            {canEdit && (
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

        {/* Known MACs */}
        <section>
          <h2 className="text-xs font-medium text-text-primary flex items-center gap-1.5 mb-2">
            <Wifi className="h-3.5 w-3.5 text-text-muted" />
            Known MACs
          </h2>
          {knownMacs.length === 0 ? (
            <p className="text-xs text-text-muted">No MACs recorded.</p>
          ) : (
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
          )}
        </section>

        {/* Known Names */}
        <section>
          <h2 className="text-xs font-medium text-text-primary flex items-center gap-1.5 mb-2">
            <Tag className="h-3.5 w-3.5 text-text-muted" />
            Known Names
          </h2>
          {knownNames.length === 0 ? (
            <p className="text-xs text-text-muted">No names recorded.</p>
          ) : (
            <div className="space-y-1">
              {knownNames.map((n) => (
                <div key={n.id} className="flex items-center justify-between gap-2 py-1 border-b border-border/40 last:border-0">
                  <span className="text-xs text-text-primary truncate">{n.name}</span>
                  <SourceBadge source={n.source ?? ""} />
                </div>
              ))}
            </div>
          )}
        </section>

        {/* Attached hosts */}
        <section>
          <h2 className="text-xs font-medium text-text-primary mb-2">Attached Hosts</h2>
          {hosts.length === 0 ? (
            <p className="text-xs text-text-muted">No hosts attached.</p>
          ) : (
            <div className="space-y-0.5">
              {hosts.map((h) => (
                <div key={h.id} className="flex items-center justify-between gap-2 py-1.5 border-b border-border/40 last:border-0">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="font-mono text-xs text-text-primary shrink-0">{h.stored_ip ?? h.ip_address}</span>
                    {h.hostname && (
                      <span className="text-xs text-text-muted truncate">{h.hostname}</span>
                    )}
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <DeviceTypeBadge type={h.device_type} source={h.device_type_source} />
                    <StatusBadge status={h.status ?? "unknown"} />
                    {canDetach && (
                      <button
                        type="button"
                        aria-label={`Detach ${h.stored_ip ?? h.ip_address}`}
                        onClick={() => { if (h.id) void handleDetach(h.id); }}
                        disabled={isDetaching}
                        className="p-0.5 rounded text-text-muted hover:text-danger hover:bg-danger/10 transition-colors"
                      >
                        <Link2Off className="h-3 w-3" />
                      </button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
        </section>

        <DeviceAddressHistory
          key={`assignments-${id}`}
          id={id}
          name={device.name || undefined}
        />
        <DeviceObservationHistory key={`observations-${id}`} id={id} />
        <DeviceServiceHistory key={`services-${id}`} id={id} />

        {/* Delete */}
        {canDelete && <div className="pt-2 border-t border-border">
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

      {canEdit && editing === id && (
        <DeviceSettingsDialog
          id={id}
          device={device}
          onClose={() => setEditing(undefined)}
        />
      )}
    </>
  );
}
