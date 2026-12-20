import { useState } from "react";
import { Link } from "@tanstack/react-router";
import {
  DeviceHistoryPage,
  DeviceHistorySection,
  MergedOrigin,
} from "./device-history";
import { useDeviceAssignments } from "../api/hooks/use-devices";
import type { components } from "../api/types";
import { formatAbsoluteTime } from "../lib/utils";
import { isFromPredecessor } from "../lib/merged-device";
import {
  AddressCorrectionDialog,
  CorrectAddressButton,
} from "./device-address-correction";

type Assignment = components["schemas"]["db.DeviceAddressAssignment"];

const reasons: Record<NonNullable<Assignment["end_reason"]>, string> = {
  detached: "Detached",
  reassigned: "Reassigned",
  retired: "Host retired",
  address_changed: "Address changed",
  host_deleted: "Host deleted",
};

function Timestamp({ value }: { value: string }) {
  return <time dateTime={value}>{formatAbsoluteTime(value)}</time>;
}

type LinkEvidence = NonNullable<Assignment["automatic_link"]>;

function DiscoveryReport({
  report,
}: {
  report: NonNullable<LinkEvidence["report"]>;
}) {
  return (
    <div>
      <span className="font-mono">{report.observed_ip}</span>
      {report.observed_at && (
        <>
          {" "}
          · <Timestamp value={report.observed_at} />
        </>
      )}
      <div className="text-text-muted">
        <bdi>{report.observer_name}</bdi>
        {report.discovery_method && (
          <> · {report.discovery_method.toUpperCase()}</>
        )}
      </div>
    </div>
  );
}

function AutomaticLink({ evidence }: { evidence: LinkEvidence }) {
  const {
    prior_report,
    report,
    observed_mac,
    observed_network,
    observer_kind,
  } = evidence;
  if (
    evidence.reason !== "discovery_mac_match" ||
    !prior_report?.observed_ip ||
    !report?.observed_ip ||
    !observed_mac
  )
    return null;
  return (
    <details className="border-t border-border pt-1.5">
      <summary className="cursor-pointer font-medium text-text-primary">
        Linked automatically by MAC
      </summary>
      <div className="mt-2 space-y-2">
        <p>
          The same {observer_kind ?? "observer"} reported{" "}
          <span className="font-mono">{observed_mac}</span> at both addresses
          {observed_network && (
            <>
              {" "}
              on <span className="font-mono">{observed_network}</span>
            </>
          )}
          .
        </p>
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-2">
          <dt className="text-text-muted">Earlier report</dt>
          <dd>
            <DiscoveryReport report={prior_report} />
          </dd>
          <dt className="text-text-muted">Linking report</dt>
          <dd>
            <DiscoveryReport report={report} />
          </dd>
        </dl>
      </div>
    </details>
  );
}

function AssignmentRow({
  deviceId,
  assignment,
  readOnly,
  onReview,
}: {
  deviceId: string;
  assignment: Assignment;
  readOnly: boolean;
  onReview: (assignment: Assignment) => void;
}) {
  const {
    ip_address,
    host_id,
    host_available,
    networks,
    linked_at,
    recorded_at,
    ended_at,
    end_reason,
    automatic_link,
    first_observed_at,
    last_observed_at,
    recorded_device_id,
  } = assignment;
  const fromPredecessor = isFromPredecessor(deviceId, recorded_device_id);
  return (
    <li className="space-y-1.5 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        {host_available && host_id ? (
          <Link
            to="/hosts"
            search={{ hostId: host_id }}
            className="font-mono text-accent hover:underline"
          >
            {ip_address}
          </Link>
        ) : (
          <span className="font-mono text-text-primary">{ip_address}</span>
        )}
        <span className="flex items-baseline gap-2">
          <span
            className={
              ended_at ? "text-text-muted" : "font-medium text-text-primary"
            }
          >
            {ended_at
              ? (end_reason && reasons[end_reason]) || "Ended"
              : "Current"}
          </span>
          {!fromPredecessor && !readOnly && (
            <CorrectAddressButton
              deviceId={deviceId}
              assignment={assignment}
              onReview={onReview}
            />
          )}
        </span>
      </div>
      <MergedOrigin deviceId={deviceId} recordedId={recorded_device_id} />
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
        <dt className="text-text-muted">Linked</dt>
        <dd>
          {linked_at ? (
            <Timestamp value={linked_at} />
          ) : (
            <>
              Start unknown
              {recorded_at && (
                <>
                  {" "}
                  · tracked since <Timestamp value={recorded_at} />
                </>
              )}
            </>
          )}
        </dd>
        {ended_at && (
          <>
            <dt className="text-text-muted">Ended</dt>
            <dd>
              <Timestamp value={ended_at} />
            </dd>
          </>
        )}
        <dt className="text-text-muted">Networks at the time</dt>
        <dd>
          {networks?.length
            ? networks.map((network) => (
                <div key={network.id}>
                  <bdi>{network.name}</bdi>{" "}
                  <span className="font-mono">{network.cidr}</span>
                </div>
              ))
            : "None recorded"}
        </dd>
        {first_observed_at ? (
          <>
            <dt className="text-text-muted">First observed</dt>
            <dd>
              <Timestamp value={first_observed_at} />
            </dd>
            <dt className="text-text-muted">Last observed</dt>
            <dd>
              <Timestamp value={last_observed_at ?? first_observed_at} />
            </dd>
          </>
        ) : (
          <>
            <dt className="text-text-muted">Observations</dt>
            <dd>
              {automatic_link
                ? "No retained observations during the link"
                : "No retained observations for this assignment"}
            </dd>
          </>
        )}
      </dl>
      {automatic_link && <AutomaticLink evidence={automatic_link} />}
    </li>
  );
}

function AssignmentList({
  id,
  name,
  readOnly,
}: {
  id: string;
  name: string;
  readOnly: boolean;
}) {
  const [page, setPage] = useState(1);
  const [reviewing, setReviewing] = useState<Assignment>();
  const query = useDeviceAssignments(id, page);
  const live = reviewing
    ? query.data?.data?.find((row) => row.id === reviewing.id)
    : undefined;
  return (
    <>
      {reviewing && !readOnly && (
        <AddressCorrectionDialog
          key={reviewing.id}
          deviceId={id}
          deviceName={name}
          assignment={reviewing}
          live={live}
          onClose={() => setReviewing(undefined)}
        />
      )}
      <DeviceHistoryPage
        query={query}
        page={page}
        setPage={setPage}
        emptyMessage="No IP assignments recorded."
        errorMessage="Could not load IP assignments."
      >
        {(rows) => (
          <ul aria-label="IP assignments" className="space-y-2">
            {rows.map((row) => (
              <AssignmentRow
                key={row.id}
                deviceId={id}
                assignment={row}
                readOnly={readOnly}
                onReview={setReviewing}
              />
            ))}
          </ul>
        )}
      </DeviceHistoryPage>
    </>
  );
}

export function DeviceAddressHistory({
  id,
  name = "this device",
  readOnly = false,
}: {
  id: string;
  name?: string;
  readOnly?: boolean;
}) {
  return (
    <DeviceHistorySection title="IP assignment history">
      <AssignmentList id={id} name={name} readOnly={readOnly} />
    </DeviceHistorySection>
  );
}
