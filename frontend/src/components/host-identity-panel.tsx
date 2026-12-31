import { RefreshCw, Info } from "lucide-react";

import { cn } from "../lib/utils";
import { identitySourceLabel } from "../lib/identity-sources";
import { HostDNSZoneRecords } from "./host-dns-zone-records";
import { useCan } from "../lib/permissions";
import { Button } from "./button";
import { useUpdateCustomName, useRefreshIdentity } from "../api/hooks/use-hosts";
import { useToast } from "./toast-provider";
import type { HandlersHostResponse, HandlersNameCandidateResponse } from "../api/generated";

type HostResponse = HandlersHostResponse;
type NameCandidate = HandlersNameCandidateResponse;

// DNS eligibility applies to selecting a display name. A pending lookup
// does not invalidate other metadata reported by the certificate.
function NameStatus({ candidate }: { candidate: NameCandidate }) {
  const reason = candidate.not_usable_reason;
  if (candidate.source === "cert" && reason === "not looked up in DNS yet") {
    return (
      <details className="inline-block align-middle text-left text-[11px] text-text-muted">
        <summary
          className="cursor-pointer list-none rounded p-1 hover:text-text-primary focus-visible:ring-1"
          aria-label={`Certificate name details for ${candidate.name ?? "this host"}`}
          title="Certificate name details"
        >
          <Info className="h-3.5 w-3.5" aria-hidden="true" />
        </summary>
        <span className="block max-w-44 whitespace-normal">
          DNS hasn’t been checked for this name. It can’t be selected automatically yet.
          Other certificate details can still help identify the device.
        </span>
      </details>
    );
  }
  return <span className="text-danger/70 text-[11px]">{reason ?? "unusable"}</span>;
}

export function HostIdentityPanel({ host }: { host: HostResponse }) {
  const candidates = host.name_candidates ?? [];
  const displayName = host.display_name ?? host.ip_address ?? "—";
  const source = host.display_name_source ?? "ip";
  const { toast } = useToast();
  const update = useUpdateCustomName();
  const refresh = useRefreshIdentity();

  const hostId = host.id ?? "";
  const canRename = useCan("PATCH", `/hosts/${hostId}/custom-name`);
  const canRefresh =
    useCan("POST", `/smart-scan/hosts/${hostId}/refresh-identity`) && !host.ip_vacated;

  async function onUseCandidate(candidate: NameCandidate) {
    if (!hostId || !candidate.name) return;
    try {
      await update.mutateAsync({ hostId, customName: candidate.name });
      toast.success("Custom name saved");
    } catch (e) {
      toast.error(e instanceof Error ? `Failed to save custom name: ${e.message}` : "Failed to save custom name");
    }
  }

  async function onRefresh() {
    if (!hostId) return;
    try {
      await refresh.mutateAsync(hostId);
      toast.success(
        "Identity refresh queued — candidates update when the scan completes.",
      );
    } catch (e) {
      toast.error(
        e instanceof Error
          ? `Failed to queue identity refresh: ${e.message}`
          : "Failed to queue identity refresh",
      );
    }
  }

  return (
    <div className="space-y-5">
      <section>
        <h4 className="text-[10px] uppercase tracking-wide text-text-muted mb-2">
          Name sources (ranked)
        </h4>
        <div className="rounded-md border border-border overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="bg-surface-raised text-[10px] uppercase text-text-muted">
              <tr>
                <th className="text-left px-3 py-1.5 font-medium">Name</th>
                <th className="text-left px-3 py-1.5 font-medium">Source</th>
                <th className="text-left px-3 py-1.5 font-medium">Observed</th>
                <th className="px-3 py-1.5" />
              </tr>
            </thead>
            <tbody>
              {candidates.length === 0 ? (
                <tr>
                  <td
                    colSpan={4}
                    className="px-3 py-4 text-center text-text-muted italic"
                  >
                    No name candidates have been observed for this host yet.
                  </td>
                </tr>
              ) : (
                candidates.map((c, i) => (
                  <CandidateRow
                    key={`${c.source ?? "src"}-${c.name ?? ""}-${i}`}
                    candidate={c}
                    winning={
                      c.usable === true &&
                      c.source === source &&
                      c.name === displayName
                    }
                    onUse={canRename ? () => void onUseCandidate(c) : undefined}
                    busy={update.isPending}
                  />
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {(host.dns_zone_records?.length ?? 0) > 0 && (
        <section>
          <h4 className="text-[10px] uppercase tracking-wide text-text-muted mb-2">
            DNS zone names
          </h4>
          <HostDNSZoneRecords records={host.dns_zone_records} />
        </section>
      )}

      <section className="flex flex-wrap gap-2 items-center justify-between">
        {canRefresh && <Button
          size="sm"
          variant="secondary"
          onClick={() => void onRefresh()}
          loading={refresh.isPending}
          icon={<RefreshCw className="h-3 w-3" />}
        >
          Refresh identity now
        </Button>}
        <span className="text-[11px] text-text-muted flex items-center gap-1">
          <Info className="h-3 w-3" />
          Auto-runs via SmartScan when a host lacks a name.
        </span>
      </section>
    </div>
  );
}

function CandidateRow({
  candidate,
  winning,
  onUse,
  busy,
}: {
  candidate: NameCandidate;
  winning: boolean;
  /** Undefined when the session may not set the custom name. */
  onUse?: () => void;
  busy: boolean;
}) {
  const observedAt = candidate.observed_at;
  return (
    <tr
      className={cn(
        "border-t border-border",
        candidate.usable === false && "text-text-muted",
      )}
    >
      <td className="px-3 py-2 break-all">
        {winning ? <span className="text-success mr-1">✓</span> : null}
        <span className={winning ? "font-semibold" : ""}>
          {candidate.name ?? "—"}
        </span>
      </td>
      <td className="px-3 py-2">
        <SourceBadge source={candidate.source ?? ""} />
      </td>
      <td className="px-3 py-2 text-text-muted whitespace-nowrap">
        {observedAt ? formatRelative(observedAt) : "—"}
      </td>
      <td className="px-3 py-2 text-right">
        {candidate.usable === false ? (
          <NameStatus candidate={candidate} />
        ) : winning ? (
          <span className="whitespace-nowrap text-success text-[11px]">selected</span>
        ) : onUse && (
          <button
            type="button"
            onClick={onUse}
            disabled={busy}
            className="whitespace-nowrap text-[11px] text-accent hover:underline disabled:text-text-muted"
          >
            use
          </button>
        )}
      </td>
    </tr>
  );
}

function SourceBadge({ source }: { source: string }) {
  if (!source) return null;
  return (
    <span
      className={cn(
        "inline-block whitespace-nowrap px-1.5 py-0.5 rounded text-[10px] uppercase tracking-wide",
        source === "dns_zone" ? "bg-accent/10 text-accent" : "bg-surface text-text-muted",
      )}
    >
      {identitySourceLabel(source)}
    </span>
  );
}

function formatRelative(iso: string): string {
  const then = Date.parse(iso);
  if (Number.isNaN(then)) return "—";
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) return `${seconds}s ago`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  return `${days}d ago`;
}
