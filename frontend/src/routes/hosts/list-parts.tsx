// Pieces of the hosts list: loading rows and cells.

import { Skeleton, StatusBadge } from "../../components";
import { Td } from "../../components/data-table";
import { tableStyles } from "../../lib/table-styles";
import { formatPortTime } from "../../lib/scan-time";
import { cn, formatDuration, formatRelativeTime } from "../../lib/utils";
import { HostSpeed } from "./host-speed";
import { LOW_CONFIDENCE } from "./list-filters";
import { ProductLabel } from "./products-cell";
import type { HostResponse, HostWithDetails } from "./types";

export function HostAlertBadges({ host }: { host: HostResponse }) {
  const count = host.pending_mac_conflicts ?? 0;
  const badge = "block w-fit mt-1 rounded-full bg-warning/10 text-warning border border-warning/20 px-1.5 py-0.25 font-sans text-[10px]";
  return (
    <>
      {count > 0 && <span className={badge}>{count} MAC conflict{count === 1 ? "" : "s"}</span>}
      {host.ignore_scanning && <span className={badge}>Scanning paused</span>}
    </>
  );
}

export function SkeletonRows({
  count,
  colVis,
}: {
  count: number;
  colVis: Record<string, boolean>;
}) {
  return (
    <>
      {Array.from({ length: count }).map((_, i) => (
        <tr key={i} className={tableStyles.row}>
          <Td className={tableStyles.checkCell}>
            <Skeleton className="h-3 w-3 rounded" />
          </Td>
          <Td>
            <Skeleton className="h-3 w-28" />
          </Td>
          {colVis.hostname && (
            <Td>
              <Skeleton className="h-3 w-36" />
            </Td>
          )}
          {colVis.status && <Td><Skeleton className="h-4 w-14" /></Td>}
          {colVis.device_type && (
            <Td>
              <Skeleton className="h-4 w-20" />
            </Td>
          )}
          {colVis.products && (
            <Td>
              <Skeleton className="h-3 w-28" />
            </Td>
          )}
          {colVis.confidence && (
            <Td>
              <Skeleton className="h-3 w-10" />
            </Td>
          )}
          {["speed", "portTime"].map((key) => colVis[key] && (
            <Td key={key}>
              <Skeleton className="h-3 w-16" />
            </Td>
          ))}
          {colVis.os && (
            <Td>
              <Skeleton className="h-3 w-20" />
            </Td>
          )}
          {colVis.software && <Td><Skeleton className="h-3 w-24" /></Td>}
          {colVis.mac && (
            <Td>
              <Skeleton className="h-3 w-32" />
            </Td>
          )}
          {colVis.vendor && (
            <Td>
              <Skeleton className="h-3 w-24" />
            </Td>
          )}
          {colVis.ports && (
            <Td>
              <Skeleton className="h-3 w-20" />
            </Td>
          )}
          {colVis.tags && (
            <Td>
              <Skeleton className="h-3 w-24" />
            </Td>
          )}
          {colVis.last_seen && (
            <Td>
              <Skeleton className="h-3 w-8" />
            </Td>
          )}
          {["scans", "score", "portScan"].map((key) => colVis[key] && (
            <Td key={key}>
              <Skeleton className="h-3 w-8" />
            </Td>
          ))}
        </tr>
      ))}
    </>
  );
}

/** The confidence cell: a percentage for inferred types, else who settled the type. */
function ConfidenceCell({ host }: { host: HostResponse }) {
  if (host.device_type_source === "manual" || host.device_type_source === "confirmed") {
    return <span className="text-text-muted">{host.device_type_source}</span>;
  }
  if (host.device_type_source === "inferred" && host.device_type_confidence != null) {
    const low = host.device_type_confidence <= LOW_CONFIDENCE;
    return (
      <span className={cn("tabular-nums", low ? "text-warning" : "text-text-secondary")}>
        {host.device_type_confidence}%
      </span>
    );
  }
  return <span className="text-text-muted">—</span>;
}

/** When the host was last port-scanned; the title gives the number of ports. */
function PortScanCell({ host }: { host: HostResponse }) {
  if (!host.last_port_scan_at) return <span className="text-text-muted">Never</span>;
  const ports = host.last_port_scan_ports;
  return (
    <span title={ports ? `${ports.toLocaleString()} ${ports === 1 ? "port" : "ports"}` : undefined}>
      {formatRelativeTime(host.last_port_scan_at)}
    </span>
  );
}

/** Whether the host answers, as a colored dot. */
export function StatusDot({ status = "unknown" }: { status?: string }) {
  return (
    <span title={status} className={cn(
      "size-2 shrink-0 rounded-full",
      status === "up" ? "bg-success" : status === "down" ? "bg-danger" : "bg-text-muted",
    )}>
      <span className="sr-only">{status}</span>
    </span>
  );
}

/** The time a scan took per port; the title gives the scan it comes from. */
function PortTime({ host }: { host: HostResponse }) {
  return (
    <span
      title={
        host.scan_duration_ms && host.scan_port_count
          ? `${formatDuration(host.scan_duration_ms)} across ${host.scan_port_count.toLocaleString()} ` +
            `${host.scan_port_count === 1 ? "port" : "ports"} · latest measured scan without service or OS detection`
          : "No time per port from a scan without service or OS detection"
      }
    >
      {formatPortTime(host.scan_duration_ms, host.scan_port_count)}
    </span>
  );
}

/** The number of open ports, or a dash when the host was never seen with any. */
function OpenPorts({ host }: { host: HostWithDetails }) {
  const count = host.open_ports ?? 0;
  return count > 0 || (host.open_ports === 0 && (host.observed_ports ?? 0) > 0)
    ? count
    : <span className="text-text-muted">—</span>;
}

/** What a column of the hosts list shows for a host, for the columns with a plain value. */
export function HostValue({ host, column }: { host: HostResponse; column: string }) {
  switch (column) {
    case "status": return <StatusBadge status={host.status ?? "unknown"} />;
    case "confidence": return <ConfidenceCell host={host} />;
    case "speed": return <HostSpeed ms={host.response_time_avg_ms} />;
    case "portTime": return <PortTime host={host} />;
    case "os": return <ProductLabel host={host} kind="os" />;
    case "software": return <ProductLabel host={host} kind="software" />;
    case "mac": return host.mac_address ?? "—";
    case "vendor": return <span className="block max-w-52 truncate" title={host.vendor}>{host.vendor ?? "—"}</span>;
    case "ports": return <OpenPorts host={host as HostWithDetails} />;
    case "last_seen": return host.last_seen ? formatRelativeTime(host.last_seen) : "—";
    case "scans": return host.scan_count ?? "—";
    case "score": return host.knowledge_score ?? "—";
    case "portScan": return <PortScanCell host={host} />;
    default: return null;
  }
}

export function HostTags(props: { host: HostResponse; onFilter: (tag: string) => void }) {
  return <Td onClick={(event) => event.stopPropagation()}><HostTagList {...props} /></Td>;
}

export function HostTagList({ host, onFilter }: { host: HostResponse; onFilter: (tag: string) => void }) {
  const tags = new Set([...(host.automatic_tags ?? []), ...(host.tags ?? [])]);
  return (
      <div onClick={(event) => event.stopPropagation()} className="flex max-w-56 gap-1 overflow-x-auto">
        {!tags.size && <span className="text-text-muted">—</span>}
        {[...tags].map((tag) => (
          <button
            key={tag}
            type="button"
            title={host.automatic_tags?.includes(tag) ? `${tag} · Automatic · at least 100 ms/port and 10 s total` : tag}
            onClick={() => onFilter(tag)}
            className="shrink-0 max-w-52 truncate px-1.5 py-0.5 rounded-full text-[11px] font-medium bg-accent/15 text-accent border border-accent/20 hover:bg-accent/25 transition-colors cursor-pointer"
          >
            {tag}
          </button>
        ))}
      </div>
  );
}
