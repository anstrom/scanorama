import type { DbHostDNSRecord } from "../api/generated";

type HostDNSRecord = DbHostDNSRecord;

// Where a host's display name or a name candidate came from, as the identity
// resolver tags it (services.Source in internal/services/identity.go).
const IDENTITY_SOURCE_LABELS: Record<string, string> = {
  custom: "Custom",
  manual: "Manual",
  mdns: "mDNS",
  "cast.info": "Cast device information",
  "airplay.info": "AirPlay device information",
  snmp: "SNMP",
  dns_zone: "DNS Zone",
  ptr: "PTR",
  cert: "Cert",
  hostname: "Hostname",
  ip: "IP",
};

/** The setting that holds the order name sources are tried in. */
export const IDENTITY_RANK_KEY = "identity.rank_order";

/** The order without a saved one (services.DefaultIdentityRankOrder). */
export const DEFAULT_RANK_ORDER: readonly string[] = ["cert", "mdns", "snmp", "dns_zone", "ptr"];

/**
 * The order the server uses for a saved identity.rank_order value: the known
 * sources it lists, each once, then the ones it leaves out in default order.
 */
export function parseRankOrder(value: string): string[] {
  let saved: unknown;
  try {
    saved = JSON.parse(value);
  } catch {
    saved = [];
  }
  const listed = Array.isArray(saved) ? saved.filter((s) => DEFAULT_RANK_ORDER.includes(s)) : [];
  return [...new Set<string>([...listed, ...DEFAULT_RANK_ORDER])];
}

/** A readable label for an identity source, e.g. "DNS Zone" for dns_zone. */
export function identitySourceLabel(source: string): string {
  return Object.hasOwn(IDENTITY_SOURCE_LABELS, source) ? IDENTITY_SOURCE_LABELS[source] : source;
}

/**
 * The name to show next to a host's address: its display name, or undefined
 * when it has none and the address stands in for it.
 */
export function hostDisplayName(host: {
  display_name?: string;
  display_name_source?: string;
  ip_address?: string;
}): string | undefined {
  if (host.display_name_source === "ip" || host.display_name === host.ip_address) return undefined;
  return host.display_name || undefined;
}

const RECORD_TYPE_ORDER: Record<string, number> = { A: 0, AAAA: 0, CNAME: 1 };

/**
 * A host's zone records in display order, each name once per zone: address
 * records (the host's own names) before CNAME aliases and other types, then
 * by name.
 */
export function sortHostDNSZoneRecords(records: HostDNSRecord[]): HostDNSRecord[] {
  const seen = new Set<string>();
  const unique = records.filter((r) => {
    const key = [r.zone_id, r.fqdn?.toLowerCase(), r.record_type, r.value].join("|");
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  const rank = (r: HostDNSRecord) => RECORD_TYPE_ORDER[r.record_type ?? ""] ?? 2;
  return unique.sort(
    (a, b) => rank(a) - rank(b) || (a.fqdn ?? "").localeCompare(b.fqdn ?? ""),
  );
}
