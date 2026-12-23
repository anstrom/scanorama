import { AlertTriangle } from "lucide-react";
import { Skeleton } from "../../components";
import { cn } from "../../lib/utils";
import type { DNSZone, DNSZoneProvider } from "../../api/hooks/use-dns-zones";
import { DNS_ZONE_PROVIDER_LABELS, isAzureProvider } from "./dns-zone-format";

// ── Badges ────────────────────────────────────────────────────────────────────

export function DNSZoneProviderBadge({ provider }: { provider?: string }) {
  const label =
    DNS_ZONE_PROVIDER_LABELS[provider as DNSZoneProvider] ?? provider ?? "—";
  return (
    <span
      className={cn(
        "inline-flex items-center px-1.5 py-0.5 rounded text-[11px] font-medium whitespace-nowrap",
        isAzureProvider(provider)
          ? "bg-accent/15 text-accent"
          : "bg-surface-raised text-text-secondary border border-border/60",
      )}
    >
      {label}
    </span>
  );
}

export function DNSZoneEnabledBadge({ enabled }: { enabled: boolean }) {
  return (
    <span
      className={cn(
        "inline-flex items-center px-1.5 py-0.5 rounded text-[11px] font-medium",
        enabled
          ? "bg-success/15 text-success"
          : "bg-text-muted/15 text-text-muted",
      )}
    >
      {enabled ? "enabled" : "disabled"}
    </span>
  );
}

/**
 * A warning for an unreadable credential or a failed sync. The tooltip shows the
 * error; screen readers get it as text, which a control can also point its
 * aria-describedby at through id. Renders nothing for a healthy zone.
 */
export function DNSZoneErrorIndicator({ zone, id }: { zone: DNSZone; id?: string }) {
  const error = zone.credential_error || (zone.last_error && `Last sync failed: ${zone.last_error}`);
  if (!error) return null;
  return (
    <span title={error} className="inline-flex">
      <AlertTriangle
        className="h-3.5 w-3.5 text-danger shrink-0"
        aria-hidden="true"
      />
      <span id={id} className="sr-only">{error}</span>
    </span>
  );
}

// ── Skeleton rows ─────────────────────────────────────────────────────────────

export function DNSZoneSkeletonRows({ columns }: { columns: number }) {
  return (
    <>
      {Array.from({ length: 3 }).map((_, i) => (
        <tr key={i} className="border-b border-border/50">
          {Array.from({ length: columns }).map((__, j) => (
            <td key={j} className="px-4 py-2.5">
              <Skeleton className="h-3 w-20" />
            </td>
          ))}
        </tr>
      ))}
    </>
  );
}
