import { useState } from "react";
import { useDeviceServiceHistory } from "../api/hooks/use-devices";
import type { components } from "../api/types";
import { Observer } from "../components/observation-source";
import { formatAbsoluteTime } from "../lib/utils";
import {
  DeviceHistoryPage,
  DeviceHistorySection,
  MergedOrigin,
} from "./device-history";

type ServiceRecord = components["schemas"]["db.DeviceServiceRecord"];

function ServiceRow({
  deviceId,
  row,
}: {
  deviceId: string;
  row: ServiceRecord;
}) {
  const {
    port,
    protocol,
    service_name,
    service_product,
    service_version,
    observed_ip,
    observed_at,
    recorded_device_id,
  } = row;
  const software = [service_product, service_version].filter(Boolean).join(" ");
  return (
    <li className="space-y-1 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <span className="font-mono text-text-primary">
          {port}
          {protocol && `/${protocol}`}
          {service_name && (
            <span className="font-sans text-text-secondary">
              {" "}
              {service_name}
            </span>
          )}
        </span>
        {observed_at && (
          <time dateTime={observed_at}>{formatAbsoluteTime(observed_at)}</time>
        )}
      </div>
      {software && <div>{software}</div>}
      <div>
        <span className="font-mono">{observed_ip}</span>
        {" · "}
        <span title={row.run_id}>Scan</span>
        {" · "}
        <Observer observation={row} />
      </div>
      <MergedOrigin deviceId={deviceId} recordedId={recorded_device_id} />
    </li>
  );
}

function ServiceList({ id }: { id: string }) {
  const [page, setPage] = useState(1);
  const query = useDeviceServiceHistory(id, page);
  return (
    <DeviceHistoryPage
      query={query}
      page={page}
      setPage={setPage}
      emptyMessage="No open ports recorded for this device."
      errorMessage="Could not load service history."
    >
      {(rows) => (
        <>
          <p className="text-text-muted">
            Only scans with a recorded link to this device appear here. Open
            ports may have changed since the scan.
          </p>
          <ul aria-label="Device services" className="space-y-2">
            {rows.map((row, index) => (
              <ServiceRow
                deviceId={id}
                key={`${row.host_id}:${row.run_id}:${row.port}:${row.protocol ?? index}`}
                row={row}
              />
            ))}
          </ul>
        </>
      )}
    </DeviceHistoryPage>
  );
}

export function DeviceServiceHistory({ id }: { id: string }) {
  return (
    <DeviceHistorySection title="Service history">
      <ServiceList id={id} />
    </DeviceHistorySection>
  );
}
