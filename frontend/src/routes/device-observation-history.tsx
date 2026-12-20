import { useState } from "react";
import { useDeviceObservations } from "../api/hooks/use-devices";
import type { components } from "../api/types";
import { Observer, ObservationRun } from "../components/observation-source";
import { formatAbsoluteTime } from "../lib/utils";
import {
  DeviceHistoryPage,
  DeviceHistorySection,
  MergedOrigin,
} from "./device-history";

type Observation = components["schemas"]["db.DeviceObservation"];

function Sighting({ deviceId, row }: { deviceId: string; row: Observation }) {
  const {
    observed_ip,
    observed_at,
    observed_mac,
    observed_network,
    discovery_method,
    discovery_response,
    device_id_at_observation,
  } = row;
  return (
    <li className="space-y-1 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <span className="font-mono text-text-primary">{observed_ip}</span>
        {observed_at && (
          <time dateTime={observed_at}>{formatAbsoluteTime(observed_at)}</time>
        )}
      </div>
      <div>
        <span title={row.run_id}>
          <ObservationRun observation={row} />
        </span>
        {" · "}
        <Observer observation={row} />
      </div>
      <MergedOrigin deviceId={deviceId} recordedId={device_id_at_observation} />
      {observed_mac && (
        <div>
          Reported MAC <span className="font-mono">{observed_mac}</span>
        </div>
      )}
      {observed_network && (
        <div>
          Network <span className="font-mono">{observed_network}</span>
        </div>
      )}
      {(discovery_method || discovery_response) && (
        <div>
          {[
            discovery_method && `Method ${discovery_method.toUpperCase()}`,
            discovery_response === "arp-response" && "ARP reply",
          ]
            .filter(Boolean)
            .join(" · ")}
        </div>
      )}
    </li>
  );
}

function ObservationList({ id }: { id: string }) {
  const [page, setPage] = useState(1);
  const query = useDeviceObservations(id, page);
  return (
    <DeviceHistoryPage
      query={query}
      page={page}
      setPage={setPage}
      emptyMessage="No observations recorded for this device."
      errorMessage="Could not load device observations."
    >
      {(rows) => (
        <>
          <p className="text-text-muted">
            Only sightings attributed to this device when recorded appear here.
            An address may now belong to another device.
          </p>
          <ul aria-label="Device observations" className="space-y-2">
            {rows.map((row) => (
              <Sighting
                deviceId={id}
                key={`${row.host_id}:${row.observation_kind}:${row.run_id}`}
                row={row}
              />
            ))}
          </ul>
        </>
      )}
    </DeviceHistoryPage>
  );
}

export function DeviceObservationHistory({ id }: { id: string }) {
  return (
    <DeviceHistorySection title="Observation history">
      <ObservationList id={id} />
    </DeviceHistorySection>
  );
}
