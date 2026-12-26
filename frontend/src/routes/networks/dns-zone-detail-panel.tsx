import { useEffect, useRef, useState } from "react";
import { Link } from "@tanstack/react-router";
import { Pencil, X } from "lucide-react";
import { Button } from "../../components/button";
import { PaginationBar, Skeleton } from "../../components";
import { DNSRecordTypeBadge } from "../../components/dns-record-type-badge";
import { useToast } from "../../components/toast-provider";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import {
  useDeleteDNSZone,
  useDNSZoneRecords,
  type DNSZone,
  type DNSZoneRecordParams,
  type DNSZoneRecordType,
} from "../../api/hooks/use-dns-zones";
import { useCan } from "../../lib/permissions";
import { cn, formatAbsoluteTime, formatRelativeTime } from "../../lib/utils";
import {
  DNSZoneEnabledBadge,
  DNSZoneProviderBadge,
} from "./dns-zone-shared";
import { formatSyncInterval, isAzureProvider } from "./dns-zone-format";
import { describeSync } from "./dns-zone-format";
import { DNSZoneSyncButton, type DNSZoneSyncOutcome } from "./dns-zone-sync-button";

const RECORDS_PAGE_SIZE = 25;
const SEARCH_DEBOUNCE_MS = 300;
const RECORD_TYPES: DNSZoneRecordType[] = ["A", "AAAA", "CNAME", "TXT", "SRV"];

type MatchFilter = "all" | "matched" | "unmatched";

function MetaRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div className="flex gap-2 text-xs">
      <span className="text-text-muted w-32 shrink-0">{label}</span>
      <span className="text-text-secondary break-all">{value ?? "—"}</span>
    </div>
  );
}

const selectClass = cn(
  "px-2 py-1 text-xs rounded border border-border",
  "bg-surface text-text-primary",
  "focus:outline-none focus:ring-1 focus:ring-border",
);

// ── Records ───────────────────────────────────────────────────────────────────

function DNSZoneRecordsSection({ zoneId }: { zoneId: string }) {
  const [page, setPage] = useState(1);
  const [match, setMatch] = useState<MatchFilter>("all");
  const [type, setType] = useState<"" | DNSZoneRecordType>("");
  const [search, setSearch] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(
    () => () => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
    },
    [],
  );

  function handleSearch(value: string) {
    setSearch(value);
    if (debounceRef.current) clearTimeout(debounceRef.current);
    debounceRef.current = setTimeout(() => {
      setDebouncedSearch(value.trim());
      setPage(1);
    }, SEARCH_DEBOUNCE_MS);
  }

  const params: DNSZoneRecordParams = {
    page,
    page_size: RECORDS_PAGE_SIZE,
    ...(match !== "all" ? { matched: match === "matched" } : {}),
    ...(type ? { type } : {}),
    ...(debouncedSearch ? { search: debouncedSearch } : {}),
  };
  const { data, isLoading, isError, error } = useDNSZoneRecords(zoneId, params);
  const records = data?.data ?? [];
  const totalPages = Math.max(1, data?.pagination?.total_pages ?? 1);
  // A sync or refetch can leave fewer pages than the one shown.
  if (data && page > totalPages) setPage(totalPages);
  const total = data?.pagination?.total_items;

  return (
    <section className="space-y-2">
      <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
        Records{total != null ? ` (${total})` : ""}
      </h3>
      <div className="flex flex-wrap items-center gap-2">
        <select
          value={match}
          onChange={(e) => {
            setMatch(e.target.value as MatchFilter);
            setPage(1);
          }}
          aria-label="Filter records by host match"
          className={selectClass}
        >
          <option value="all">All</option>
          <option value="matched">Matched</option>
          <option value="unmatched">Unmatched</option>
        </select>
        <select
          value={type}
          onChange={(e) => {
            setType(e.target.value as "" | DNSZoneRecordType);
            setPage(1);
          }}
          aria-label="Filter records by type"
          className={selectClass}
        >
          <option value="">All types</option>
          {RECORD_TYPES.map((t) => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </select>
        <input
          type="search"
          value={search}
          onChange={(e) => handleSearch(e.target.value)}
          placeholder="Search name, value or IP…"
          aria-label="Search records"
          className={cn(selectClass, "flex-1 min-w-32 placeholder:text-text-muted")}
        />
      </div>

      <div className="rounded border border-border overflow-x-auto">
        <table className="w-full text-xs border-collapse">
          <thead>
            <tr className="bg-surface-raised border-b border-border text-left text-text-secondary">
              <th className="px-3 py-2 font-medium">Name</th>
              <th className="px-3 py-2 font-medium">Type</th>
              <th className="px-3 py-2 font-medium">Value</th>
              <th className="px-3 py-2 font-medium">IP</th>
              <th className="px-3 py-2 font-medium text-right">TTL</th>
              <th className="px-3 py-2 font-medium">Host</th>
            </tr>
          </thead>
          <tbody>
            {isLoading ? (
              Array.from({ length: 4 }).map((_, i) => (
                <tr key={i} className="border-b border-border/50">
                  <td colSpan={6} className="px-3 py-2">
                    <Skeleton className="h-3 w-full" />
                  </td>
                </tr>
              ))
            ) : isError && !data ? (
              <tr>
                <td colSpan={6} className="px-3 py-6 text-center text-danger">
                  {error instanceof Error ? error.message : "Failed to load records."}
                </td>
              </tr>
            ) : records.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-3 py-6 text-center text-text-muted">
                  {match !== "all" || type || debouncedSearch
                    ? "No records match these filters."
                    : "No records synced yet."}
                </td>
              </tr>
            ) : (
              records.map((r) => (
                <tr key={r.id} className="border-b border-border/50 last:border-0">
                  <td className="px-3 py-2 font-mono text-text-primary break-all">{r.fqdn}</td>
                  <td className="px-3 py-2">
                    <DNSRecordTypeBadge type={r.record_type} />
                  </td>
                  <td className="px-3 py-2 font-mono text-text-secondary break-all max-w-48">
                    {r.value || "—"}
                  </td>
                  <td className="px-3 py-2 font-mono text-text-secondary whitespace-nowrap">
                    {r.resolved_ip ?? "—"}
                  </td>
                  <td className="px-3 py-2 text-text-muted text-right tabular-nums">
                    {r.ttl ?? "—"}
                  </td>
                  <td className="px-3 py-2 whitespace-nowrap">
                    {r.host_id ? (
                      <Link
                        to="/hosts"
                        search={{ hostId: r.host_id }}
                        aria-label={`Open host ${r.resolved_ip ?? r.fqdn ?? ""}`}
                        className="text-accent hover:underline focus:outline-none focus-visible:ring-1 focus-visible:ring-accent rounded"
                      >
                        View host
                      </Link>
                    ) : (
                      <span className="text-text-muted">Unmatched</span>
                    )}
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
      {!isLoading && records.length > 0 && totalPages > 1 && (
        <PaginationBar
          page={page}
          totalPages={totalPages}
          onPrev={() => setPage((p) => Math.max(1, p - 1))}
          onNext={() => setPage((p) => Math.min(totalPages, p + 1))}
        />
      )}
    </section>
  );
}

// ── Panel ─────────────────────────────────────────────────────────────────────

export interface DNSZoneDetailPanelProps {
  zone: DNSZone;
  networkLabel: string;
  onClose: () => void;
  onEdit: () => void;
}

export function DNSZoneDetailPanel({
  zone: z,
  networkLabel,
  onClose,
  onEdit,
}: DNSZoneDetailPanelProps) {
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [syncNotice, setSyncNotice] = useState<string | null>(null);
  const itemDeleted = useRef(false);
  const dismissProps = useDialogDismiss(onClose, { itemDeleted });
  const { toast } = useToast();
  const { mutateAsync: deleteZone, isPending: isDeleting } = useDeleteDNSZone();

  const zoneId = z.id ?? "";
  const canSync = useCan("POST", `/dns-zones/${zoneId}/sync`);
  const canEdit = useCan("PUT", `/dns-zones/${zoneId}`);
  const canDelete = useCan("DELETE", `/dns-zones/${zoneId}`);
  const config = z.config ?? {};
  const secretStatus = z.credential_error ? "Unreadable" : z.has_secret ? "Stored" : "Not set";

  function handleSyncResult(outcome: DNSZoneSyncOutcome) {
    if (outcome.ok) {
      setActionError(null);
      setSyncNotice(`Synced: ${describeSync(outcome.summary)}.`);
    } else {
      setSyncNotice(null);
      setActionError(`Sync failed: ${outcome.message}`);
    }
  }

  async function handleDelete() {
    setActionError(null);
    try {
      await deleteZone(zoneId);
      toast.success(`Zone "${z.name ?? z.zone_name ?? ""}" deleted`);
      itemDeleted.current = true;
      onClose();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Delete failed.";
      setActionError(msg);
      setConfirmDelete(false);
      toast.error(msg);
    }
  }

  return (
    <>
      <div className="fixed inset-0 bg-black/40 z-40" onClick={onClose} aria-hidden="true" />
      <div
        role="dialog"
        {...dismissProps}
        aria-modal="true"
        aria-label="DNS zone details"
        className={cn(
          "fixed top-0 right-0 bottom-0 z-50",
          "w-full max-w-160",
          "bg-surface border-l border-border",
          "flex flex-col overflow-hidden",
          "shadow-xl focus:outline-none",
        )}
      >
        <div className="flex items-start justify-between gap-3 px-5 py-4 border-b border-border shrink-0">
          <div className="flex flex-col gap-1.5 min-w-0">
            <p className="text-xs text-text-muted">DNS zone</p>
            <div className="flex items-center gap-2 min-w-0">
              <h2 className="text-sm font-semibold text-text-primary truncate">
                {z.name ?? "—"}
              </h2>
              <DNSZoneProviderBadge provider={z.provider} />
              <DNSZoneEnabledBadge enabled={z.enabled ?? false} />
            </div>
            <p className="text-xs font-mono text-text-secondary truncate">{z.zone_name}</p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close panel"
            className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors shrink-0 mt-0.5"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {(canSync || canEdit || canDelete) && (
          <div className="flex items-center gap-2 px-5 py-3 border-b border-border shrink-0">
            <DNSZoneSyncButton zone={z} onResult={handleSyncResult} />
            {canEdit && (
              <Button variant="secondary" onClick={onEdit} className="text-xs h-7 px-3">
                <Pencil className="h-3 w-3 mr-1" />
                Edit
              </Button>
            )}
            {!canDelete ? null : !confirmDelete ? (
              <Button
                variant="danger"
                onClick={() => setConfirmDelete(true)}
                className="text-xs h-7 px-3"
              >
                Delete
              </Button>
            ) : (
              <div className="flex items-center gap-2">
                <span className="text-xs text-text-muted">Delete zone and its records?</span>
                <Button
                  variant="danger"
                  onClick={() => void handleDelete()}
                  loading={isDeleting}
                  className="text-xs h-7 px-3"
                >
                  Yes, delete
                </Button>
                <Button
                  variant="secondary"
                  onClick={() => setConfirmDelete(false)}
                  autoFocus
                  className="text-xs h-7 px-3"
                >
                  Cancel
                </Button>
              </div>
            )}
          </div>
        )}

        {actionError && (
          <div className="px-5 pt-3 shrink-0">
            <p
              role="alert"
              className="rounded border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger break-words"
            >
              {actionError}
            </p>
          </div>
        )}
        {syncNotice && (
          <div className="px-5 pt-3 shrink-0">
            <p role="status" className="text-xs text-success">
              {syncNotice}
            </p>
          </div>
        )}

        <div className="flex-1 overflow-y-auto px-5 py-4 space-y-5">
          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Sync
            </h3>
            <MetaRow
              label="Last synced"
              value={
                z.last_synced_at ? (
                  <span title={formatAbsoluteTime(z.last_synced_at)}>
                    {formatRelativeTime(z.last_synced_at)}
                  </span>
                ) : (
                  "Never"
                )
              }
            />
            <MetaRow
              label="Last attempt"
              value={z.last_attempted_at ? formatRelativeTime(z.last_attempted_at) : "—"}
            />
            <MetaRow label="Records" value={String(z.last_record_count ?? 0)} />
            <MetaRow label="Matched hosts" value={String(z.last_matched_hosts ?? 0)} />
            <MetaRow label="Interval" value={formatSyncInterval(z.sync_interval_minutes)} />
            {z.last_serial != null && <MetaRow label="SOA serial" value={String(z.last_serial)} />}
            {z.last_error && (
              <div role="alert" className="rounded border border-danger/30 bg-danger/10 px-3 py-2">
                <p className="text-xs font-medium text-danger">Last sync error</p>
                <p className="mt-0.5 text-xs text-text-secondary break-words whitespace-pre-wrap">
                  {z.last_error}
                </p>
              </div>
            )}
          </section>

          <section className="space-y-2">
            <h3 className="text-xs font-semibold text-text-primary uppercase tracking-wide">
              Settings
            </h3>
            <MetaRow label="Network scope" value={networkLabel} />
            {z.credential_error && (
              <p role="alert" className="text-xs text-danger">{z.credential_error}</p>
            )}
            {isAzureProvider(z.provider) ? (
              <>
                <MetaRow label="Tenant ID" value={<span className="font-mono">{config.tenant_id || "—"}</span>} />
                <MetaRow label="Client ID" value={<span className="font-mono">{config.client_id || "—"}</span>} />
                <MetaRow
                  label="Subscription ID"
                  value={<span className="font-mono">{config.subscription_id || "—"}</span>}
                />
                <MetaRow label="Resource group" value={config.resource_group || "—"} />
                <MetaRow label="Client secret" value={secretStatus} />
              </>
            ) : (
              <>
                <MetaRow label="Server" value={<span className="font-mono">{config.server || "—"}</span>} />
                <MetaRow label="TSIG key" value={config.tsig_name || "None"} />
                {config.tsig_name && (
                  <MetaRow label="TSIG algorithm" value={config.tsig_algorithm || "hmac-sha256"} />
                )}
                <MetaRow label="TSIG secret" value={secretStatus} />
              </>
            )}
            <MetaRow label="Created" value={z.created_at ? formatAbsoluteTime(z.created_at) : "—"} />
            <MetaRow label="Updated" value={z.updated_at ? formatAbsoluteTime(z.updated_at) : "—"} />
          </section>

          {zoneId && <DNSZoneRecordsSection key={zoneId} zoneId={zoneId} />}
        </div>
      </div>
    </>
  );
}
