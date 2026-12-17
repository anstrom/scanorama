// Pieces of the hosts list: loading rows and cells.

import { Skeleton } from "../../components";
import { Td } from "../../components/data-table";
import { tableStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { LOW_CONFIDENCE } from "./list-filters";
import type { HostResponse } from "./types";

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
          {colVis.confidence && (
            <Td>
              <Skeleton className="h-3 w-10" />
            </Td>
          )}
          {colVis.os && (
            <Td>
              <Skeleton className="h-3 w-20" />
            </Td>
          )}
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
          {colVis.scans && (
            <Td>
              <Skeleton className="h-3 w-8" />
            </Td>
          )}
        </tr>
      ))}
    </>
  );
}

/** The confidence cell: a percentage for inferred types, "manual" otherwise. */
export function ConfidenceCell({ host }: { host: HostResponse }) {
  if (host.device_type_source === "manual") {
    return <span className="text-text-muted">manual</span>;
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
