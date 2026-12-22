import type {
  DNSZone,
  DNSZoneProvider,
  DNSZoneSyncSummary,
} from "../../api/hooks/use-dns-zones";

// ── Labels ────────────────────────────────────────────────────────────────────

export const DNS_ZONE_PROVIDER_LABELS: Record<DNSZoneProvider, string> = {
  axfr: "AXFR",
  azure_dns: "Azure DNS",
  azure_private_dns: "Azure Private DNS",
};

export function isAzureProvider(provider?: string): boolean {
  return provider === "azure_dns" || provider === "azure_private_dns";
}

/** "Manual only" for 0 minutes, else "Every 60m", "Every 2h" or "Every 1d". */
export function formatSyncInterval(minutes?: number): string {
  const m = minutes ?? 0;
  if (m <= 0) return "Manual only";
  if (m % (24 * 60) === 0) return `Every ${m / (24 * 60)}d`;
  if (m % 60 === 0 && m >= 120) return `Every ${m / 60}h`;
  return `Every ${m}m`;
}

/** The zone's network name, "Global" without one, or "Unknown network". */
export function networkScopeLabel(
  zone: Pick<DNSZone, "network_id">,
  networkNames: Map<string, string>,
): string {
  if (!zone.network_id) return "Global";
  return networkNames.get(zone.network_id) ?? "Unknown network";
}

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

/** "12 records, 4 hosts matched" for a finished sync. */
export function describeSync(summary?: DNSZoneSyncSummary): string {
  return `${plural(summary?.record_count ?? 0, "record")}, ${plural(
    summary?.matched_hosts ?? 0,
    "host",
  )} matched`;
}
