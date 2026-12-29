import { useId, useMemo, useState } from "react";
import { Globe, Pencil, Plus, Trash2 } from "lucide-react";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useAllNetworks } from "../../api/hooks/use-networks";
import {
  useDeleteDNSZone,
  useDNSZones,
  type DNSZone,
} from "../../api/hooks/use-dns-zones";
import { useCan } from "../../lib/permissions";
import { PaginationBar } from "../../components/pagination-bar";
import { useClientPagination } from "../../hooks/use-pagination";
import { useTableKeyNav } from "../../hooks/use-table-key-nav";
import { tableStyles } from "../../lib/table-styles";
import { cn, formatAbsoluteTime, formatRelativeTime } from "../../lib/utils";
import { DNSZoneDetailPanel } from "./dns-zone-detail-panel";
import { DNSZoneModal } from "./dns-zone-modal";
import {
  DNSZoneEnabledBadge,
  DNSZoneErrorIndicator,
  DNSZoneProviderBadge,
  DNSZoneSkeletonRows,
} from "./dns-zone-shared";
import { formatSyncInterval, networkScopeLabel } from "./dns-zone-format";
import { DNSZoneSyncButton } from "./dns-zone-sync-button";

const COLUMNS = 8;

const iconButtonClass = cn(
  "p-1 rounded text-text-muted transition-colors",
  "hover:bg-surface-raised disabled:opacity-40",
);

/** Edit and delete for one zone's row; delete asks to confirm in place. */
function DNSZoneRowActions({
  zone,
  onEdit,
}: {
  zone: DNSZone;
  onEdit: () => void;
}) {
  const [confirming, setConfirming] = useState(false);
  const { toast } = useToast();
  const { mutateAsync: deleteZone, isPending } = useDeleteDNSZone();
  const zoneId = zone.id ?? "";
  const canEdit = useCan("PUT", `/dns-zones/${zoneId}`);
  const canDelete = useCan("DELETE", `/dns-zones/${zoneId}`);
  const label = zone.name ?? zone.zone_name ?? "zone";

  async function handleDelete(e: React.MouseEvent) {
    e.stopPropagation();
    try {
      await deleteZone(zoneId);
      toast.success(`Zone "${label}" deleted`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Could not delete the zone.");
      setConfirming(false);
    }
  }

  if (confirming) {
    return (
      <span className="inline-flex items-center gap-1.5" onClick={(e) => e.stopPropagation()}>
        <span className="text-text-muted">Delete?</span>
        <Button
          variant="danger"
          onClick={(e) => void handleDelete(e)}
          loading={isPending}
          aria-label={`Confirm delete ${label}`}
          className="text-[11px] h-6 px-2"
        >
          Yes
        </Button>
        <Button
          variant="secondary"
          onClick={(e) => {
            e.stopPropagation();
            setConfirming(false);
          }}
          className="text-[11px] h-6 px-2"
        >
          No
        </Button>
      </span>
    );
  }
  return (
    <>
      {canEdit && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onEdit();
          }}
          aria-label={`Edit ${label}`}
          title="Edit"
          className={cn(iconButtonClass, "hover:text-accent")}
        >
          <Pencil className="h-3.5 w-3.5" />
        </button>
      )}
      {canDelete && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            setConfirming(true);
          }}
          aria-label={`Delete ${label}`}
          title="Delete"
          className={cn(iconButtonClass, "hover:text-danger")}
        >
          <Trash2 className="h-3.5 w-3.5" />
        </button>
      )}
    </>
  );
}

function SyncStatusCell({ zone }: { zone: DNSZone }) {
  if (!zone.last_synced_at) {
    return (
      <span className="text-text-muted">
        {zone.last_error ? "Never succeeded" : "Never synced"}
      </span>
    );
  }
  return (
    <span className="whitespace-nowrap" title={formatAbsoluteTime(zone.last_synced_at)}>
      {formatRelativeTime(zone.last_synced_at)}
      <span className="text-text-muted">
        {" "}
        · {zone.last_record_count ?? 0} records · {zone.last_matched_hosts ?? 0} hosts
      </span>
    </span>
  );
}

// ── Section ───────────────────────────────────────────────────────────────────

export function DNSZonesSection() {
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [modal, setModal] = useState<{ zone?: DNSZone } | null>(null);
  const canCreate = useCan("POST", "/dns-zones");

  const errorIdPrefix = useId();

  const { data, isLoading, isError, error } = useDNSZones();
  const zones = data ?? [];
  const { rows, pagination } = useClientPagination(zones);
  const { data: networks } = useAllNetworks();
  const networkNames = useMemo(
    () =>
      new Map(
        (networks ?? [])
          .filter((n) => n.id)
          .map((n) => [n.id as string, n.name ?? n.cidr ?? ""]),
      ),
    [networks],
  );

  const selected = selectedId ? (zones.find((z) => z.id === selectedId) ?? null) : null;

  const { containerProps, isFocused, setFocusedIndex, rowProps } = useTableKeyNav({
    items: rows,
    onActivate: (zone) => setSelectedId(zone.id ?? null),
  });

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <h2 className="text-sm font-medium text-text-primary flex items-center gap-2">
          <Globe className="h-4 w-4 text-text-muted" />
          DNS Zones
        </h2>
        <p className="text-xs text-text-muted">
          Forward records synced from your DNS name hosts and add aliases.
        </p>
        <div className="flex-1" />
        {canCreate && (
          <Button
            onClick={() => setModal({})}
            variant="secondary"
            className="text-xs h-7 px-3"
          >
            <Plus className="h-3 w-3 mr-1" />
            Add zone
          </Button>
        )}
      </div>

      <div className="bg-surface rounded-lg border border-border overflow-hidden">
        <div
          {...containerProps}
          aria-label="DNS zones table"
          className={cn(tableStyles.scroll, tableStyles.region)}
        >
          <table className="w-full text-xs border-collapse min-w-160">
            <thead>
              <tr className="bg-surface-raised border-b border-border text-left">
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Name</th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Zone</th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Provider</th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Scope</th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Last Sync</th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Interval</th>
                <th className="px-4 py-2.5 font-medium text-text-secondary whitespace-nowrap">Status</th>
                <th className="px-2 py-2.5 w-24">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {isLoading ? (
                <DNSZoneSkeletonRows columns={COLUMNS} />
              ) : isError && !data ? (
                <tr>
                  <td colSpan={COLUMNS} className="px-4 py-8 text-center text-danger">
                    Failed to load DNS zones
                    {error instanceof Error ? `: ${error.message}` : "."}
                  </td>
                </tr>
              ) : zones.length === 0 ? (
                <tr>
                  <td colSpan={COLUMNS} className="px-4 py-8 text-center text-text-muted">
                    No DNS zones configured.
                    {canCreate && " Add a zone to name hosts from its A, AAAA and CNAME records."}
                  </td>
                </tr>
              ) : (
                rows.map((zone, idx) => (
                  <tr
                    key={zone.id}
                    {...rowProps(idx)}
                    onClick={() => {
                      setSelectedId(zone.id ?? null);
                      setFocusedIndex(idx);
                    }}
                    className={cn(
                      "border-b border-border/50 last:border-0 cursor-pointer transition-colors",
                      "hover:bg-surface-raised/50",
                      selectedId === zone.id && "bg-accent/8",
                      isFocused(idx) && tableStyles.rowFocused,
                    )}
                  >
                    <td className="px-4 py-2.5 text-text-primary font-medium max-w-45">
                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          setSelectedId(zone.id ?? null);
                        }}
                        aria-label={`View records of ${zone.name ?? zone.zone_name ?? "zone"}`}
                        // The label replaces the button's content, the error included.
                        aria-describedby={
                          zone.credential_error || zone.last_error ? `${errorIdPrefix}-${zone.id}` : undefined
                        }
                        className="inline-flex items-center gap-1.5 max-w-full text-left hover:text-accent focus:outline-none focus-visible:underline cursor-pointer"
                      >
                        <span className="truncate">{zone.name ?? "—"}</span>
                        <DNSZoneErrorIndicator zone={zone} id={`${errorIdPrefix}-${zone.id}`} />
                      </button>
                    </td>
                    <td className="px-4 py-2.5 font-mono text-text-secondary whitespace-nowrap">
                      {zone.zone_name ?? "—"}
                    </td>
                    <td className="px-4 py-2.5">
                      <DNSZoneProviderBadge provider={zone.provider} />
                    </td>
                    <td className="px-4 py-2.5 text-text-secondary whitespace-nowrap">
                      {networkScopeLabel(zone, networkNames)}
                    </td>
                    <td className="px-4 py-2.5 text-text-secondary">
                      <SyncStatusCell zone={zone} />
                    </td>
                    <td className="px-4 py-2.5 text-text-secondary whitespace-nowrap">
                      {formatSyncInterval(zone.sync_interval_minutes)}
                    </td>
                    <td className="px-4 py-2.5">
                      <DNSZoneEnabledBadge enabled={zone.enabled ?? false} />
                    </td>
                    <td className="px-2 py-1.5 text-right whitespace-nowrap">
                      <span className="inline-flex items-center gap-0.5">
                        <DNSZoneSyncButton zone={zone} compact />
                        <DNSZoneRowActions zone={zone} onEdit={() => setModal({ zone })} />
                      </span>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
        {pagination && <PaginationBar {...pagination} />}
      </div>

      {selected && (
        <DNSZoneDetailPanel
          key={selected.id}
          zone={selected}
          networkLabel={networkScopeLabel(selected, networkNames)}
          onClose={() => setSelectedId(null)}
          onEdit={() => setModal({ zone: selected })}
        />
      )}

      {modal && (
        <DNSZoneModal
          key={modal.zone?.id ?? "new"}
          zone={modal.zone}
          onClose={() => setModal(null)}
        />
      )}
    </div>
  );
}
