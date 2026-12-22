import type { components } from "../api/types";
import { sortHostDNSZoneRecords } from "../lib/identity-sources";
import { DNSRecordTypeBadge } from "./dns-record-type-badge";

type HostDNSRecord = components["schemas"]["db.HostDNSRecord"];

/**
 * The names synced DNS zones give a host: its A/AAAA records and the CNAME
 * aliases that resolve to it (shown as alias → target), each with its zone.
 */
export function HostDNSZoneRecords({ records }: { records?: HostDNSRecord[] }) {
  const sorted = sortHostDNSZoneRecords(records ?? []);
  if (sorted.length === 0) return null;
  return (
    <ul aria-label="DNS zone names" className="space-y-1">
      {sorted.map((r) => {
        const isAlias = r.record_type === "CNAME";
        const wildcard = r.fqdn?.startsWith("*.") ?? false;
        const zone = r.zone_label && r.zone_label !== r.zone_name
          ? `${r.zone_label} (${r.zone_name ?? ""})`
          : r.zone_name;
        return (
          <li
            key={`${r.zone_id ?? ""}-${r.fqdn ?? ""}-${r.record_type ?? ""}-${r.value ?? ""}`}
            className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-xs"
          >
            <DNSRecordTypeBadge type={r.record_type} />
            <span className="font-mono text-text-primary break-all">{r.fqdn}</span>
            {isAlias && r.value && (
              <>
                <span aria-hidden="true" className="text-text-muted">→</span>
                <span className="sr-only">alias of</span>
                <span className="font-mono text-text-secondary break-all">{r.value}</span>
              </>
            )}
            {wildcard && <span className="text-text-muted">(wildcard)</span>}
            {zone && <span className="text-text-muted">· {zone}</span>}
          </li>
        );
      })}
    </ul>
  );
}
