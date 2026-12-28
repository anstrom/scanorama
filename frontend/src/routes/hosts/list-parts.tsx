// Pieces of the hosts list: loading rows and cells.

import { Check } from "lucide-react";
import { Skeleton } from "../../components";
import { Td } from "../../components/data-table";
import { tableStyles } from "../../lib/table-styles";
import { cn, formatRelativeTime } from "../../lib/utils";
import { LOW_CONFIDENCE } from "./list-filters";
import type { HostResponse } from "./types";

export function ScanningPausedBadge() {
  return (
    <span className="block w-fit mt-1 rounded-full bg-warning/10 text-warning border border-warning/20 px-1.5 py-0.25 font-sans text-[10px]">
      Scanning paused
    </span>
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
          <Td>
            <Skeleton className="h-4 w-14" />
          </Td>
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

/** The OS family, marked when a user set or confirmed it. */
export function OSCell({ host }: { host: HostResponse }) {
  const systems = [...new Set(host.products?.filter((p) => p.kind === "os").map((p) => p.name))];
  if (!host.os_family) return <span className="text-text-muted">{systems.join(", ") || "—"}</span>;
  return (
    <span title={host.os_name ?? undefined}>
      {host.os_family}
      {host.os_source === "confirmed" && (
        <Check
          className="ml-1 inline h-3 w-3 text-text-muted"
          role="img"
          aria-label="confirmed"
        />
      )}
      {host.os_source === "manual" && (
        <span className="text-[10px] text-text-muted" aria-label="set manually">
          {" "}·&nbsp;manual
        </span>
      )}
      {systems.filter((name) => name !== host.os_family).map((name) => (
        <span key={name} className="block text-[11px] text-text-muted">Observed · {name}</span>
      ))}
    </span>
  );
}

/** The confidence cell: a percentage for inferred types, else who settled the type. */
export function ConfidenceCell({ host }: { host: HostResponse }) {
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
export function PortScanCell({ host }: { host: HostResponse }) {
  if (!host.last_port_scan_at) return <span className="text-text-muted">Never</span>;
  const ports = host.last_port_scan_ports;
  return (
    <span title={ports ? `${ports.toLocaleString()} ${ports === 1 ? "port" : "ports"}` : undefined}>
      {formatRelativeTime(host.last_port_scan_at)}
    </span>
  );
}

export function HostTags({ host, onFilter }: { host: HostResponse; onFilter: (tag: string) => void }) {
  const tags = new Set([...(host.automatic_tags ?? []), ...(host.tags ?? [])]);
  return (
    <Td onClick={(event) => event.stopPropagation()}>
      <div className="flex flex-wrap gap-1">
        {!tags.size && <span className="text-text-muted">—</span>}
        {[...tags].map((tag) => (
          <button
            key={tag}
            type="button"
            title={host.automatic_tags?.includes(tag) ? "Automatic · at least 100 ms/port and 10 s total" : undefined}
            onClick={() => onFilter(tag)}
            className="inline-flex items-center px-1.5 py-0.5 rounded-full text-[11px] font-medium bg-accent/15 text-accent border border-accent/20 hover:bg-accent/25 transition-colors cursor-pointer"
          >
            {tag}
          </button>
        ))}
      </div>
    </Td>
  );
}
