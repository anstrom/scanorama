// Pieces of the hosts list: loading rows.

import { Skeleton } from "../../components";
import { Td } from "../../components/data-table";
import { tableStyles } from "../../lib/table-styles";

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
