import { Link } from "@tanstack/react-router";
import type { components } from "../api/types";

type Observation = components["schemas"]["db.HostObservation"];

export function Observer({
  observation,
}: {
  observation: Pick<
    Observation,
    "observer_id" | "observer_kind" | "observer_name"
  >;
}) {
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

export function ObservationRun({ observation }: { observation: Observation }) {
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
