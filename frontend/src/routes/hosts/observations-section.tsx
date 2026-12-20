import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useHostObservations } from "../../api/hooks/use-host-observations";
import type { components } from "../../api/types";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { formatRelativeTime } from "../../lib/utils";
import { MetaRow } from "./meta-row";

type Observation = components["schemas"]["db.HostObservation"];

function Observer({ observation }: { observation: Observation }) {
  return (
    <span title={observation.observer_id}>
      {observation.observer_name}
      {(observation.observer_kind !== "server" ||
        observation.observer_name !== "Scanorama server") && (
        <span className="text-text-muted"> ({observation.observer_kind})</span>
      )}
    </span>
  );
}

function ObservationRun({ observation }: { observation: Observation }) {
  const { observation_kind: kind, run_id: id, run_available } = observation;
  const className = "text-accent hover:underline";
  if (run_available && id && kind === "discovery") {
    return (
      <Link to="/discovery" search={{ job: id }} className={className}>
        Discovery
      </Link>
    );
  }
  if (run_available && id && kind === "scan") {
    return (
      <Link to="/scans" search={{ scan: id }} className={className}>
        Scan
      </Link>
    );
  }
  return (
    <span
      title={kind === "enrichment" ? undefined : "Run unavailable"}
      className="capitalize"
    >
      {kind}
    </span>
  );
}

function ObservedAt({ value }: { value?: string }) {
  if (!value) return null;
  return (
    <time
      className="shrink-0 text-text-muted"
      dateTime={value}
      title={new Date(value).toLocaleString()}
    >
      {formatRelativeTime(value)}
    </time>
  );
}

function Summary({ observation }: { observation?: Observation | null }) {
  if (!observation) return <>Unknown</>;
  return (
    <>
      <Observer observation={observation} />
      <span className="block text-[11px]">
        <ObservationRun observation={observation} />
        {" · "}
        <ObservedAt value={observation.observed_at} />
      </span>
    </>
  );
}

/** Show the source and time of the last accepted enrichment. */
function EnrichmentSummary({
  observation,
}: {
  observation: Observation | null;
}) {
  if (!observation) return <>No enrichment recorded</>;
  const { observed_at, observed_mac } = observation;
  return (
    <>
      <Observer observation={observation} />
      {(observed_at || observed_mac) && (
        <span className="block text-[11px]">
          <ObservedAt value={observed_at} />
          {observed_at && observed_mac && " · "}
          {observed_mac && (
            <span title="MAC address reported by this enrichment">
              Reported MAC <span className="font-mono">{observed_mac}</span>
            </span>
          )}
        </span>
      )}
    </>
  );
}

function ObservationRow({ observation }: { observation: Observation }) {
  const {
    observed_at,
    observed_ip,
    observed_mac,
    device_id_at_observation,
    run_id,
  } = observation;
  return (
    <li className="py-1.5 border-b border-border/40 last:border-0">
      <div className="flex justify-between gap-2 text-xs">
        <span className="text-text-secondary break-all">
          <Observer observation={observation} />
        </span>
        <ObservedAt value={observed_at} />
      </div>
      <div className="text-[11px] text-text-muted break-all">
        <span title={run_id}>
          <ObservationRun observation={observation} />
        </span>
        {" · "}
        <span className="font-mono">{observed_ip}</span>
        {/* Only a MAC this sighting reported; never the host's current MAC. */}
        {observed_mac && (
          <span title="MAC address reported by this observation">
            {" · "}Reported MAC{" "}
            <span className="font-mono">{observed_mac}</span>
          </span>
        )}
        {device_id_at_observation && (
          <span title={device_id_at_observation}>
            {" · "}Device at the time {device_id_at_observation.slice(0, 8)}
          </span>
        )}
      </div>
    </li>
  );
}

export function ObservationsSection({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
  const { data, isLoading, isError } = useHostObservations(hostId, page);
  const observations = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 0;

  return (
    <section aria-label="Observation history">
      <h3 className="text-xs font-medium text-text-primary mb-3">
        Observation History
      </h3>
      {isLoading ? (
        <Skeleton className="h-12 w-full" />
      ) : isError ? (
        <p role="alert" className="text-xs text-danger">
          Could not load observation history.
        </p>
      ) : (
        <>
          <p className="mb-2 text-[11px] text-text-muted">
            Only confirmed sightings appear here. Other inventory updates can
            change Last seen.
          </p>
          <div className="space-y-1 mb-2">
            <MetaRow
              label="First discovered by"
              value={<Summary observation={data?.first_discovered_by} />}
            />
            <MetaRow
              label="Last observed by"
              value={<Summary observation={data?.last_observed_by} />}
            />
            {data?.last_enriched_by !== undefined && (
              <MetaRow
                label="Last enriched by"
                value={
                  <EnrichmentSummary observation={data.last_enriched_by} />
                }
              />
            )}
          </div>
          {observations.length === 0 ? (
            <p className="text-xs text-text-muted">
              No observations recorded for this host.
            </p>
          ) : (
            <ul>
              {observations.map((observation) => (
                <ObservationRow
                  key={`${observation.observation_kind}-${observation.run_id}`}
                  observation={observation}
                />
              ))}
            </ul>
          )}
          {totalPages > 1 && (
            <PaginationBar
              page={page}
              totalPages={totalPages}
              onPrev={() => setPage(page - 1)}
              onNext={() => setPage(page + 1)}
            />
          )}
        </>
      )}
    </section>
  );
}
