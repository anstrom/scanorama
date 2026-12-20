import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { ChevronDown, ChevronRight, History } from "lucide-react";
import { useDeviceAssignments } from "../api/hooks/use-devices";
import type { components } from "../api/types";
import { PaginationBar } from "../components/pagination-bar";
import { Skeleton } from "../components/skeleton";
import { formatAbsoluteTime } from "../lib/utils";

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

function AssignmentRow({ assignment }: { assignment: Assignment }) {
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
  } = assignment;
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
        <span
          className={
            ended_at ? "text-text-muted" : "font-medium text-text-primary"
          }
        >
          {ended_at
            ? (end_reason && reasons[end_reason]) || "Ended"
            : "Current"}
        </span>
      </div>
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

function AssignmentList({ id }: { id: string }) {
  const [page, setPage] = useState(1);
  const { data, isLoading, isError, refetch } = useDeviceAssignments(id, page);
  if (isLoading) return <Skeleton className="h-16 w-full" />;
  if (isError)
    return (
      <p role="alert" className="text-danger">
        Could not load IP assignments.{" "}
        <button
          type="button"
          className="text-accent hover:underline"
          onClick={() => void refetch()}
        >
          Retry
        </button>
      </p>
    );
  const rows = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 0;
  if (!rows.length)
    return page === 1 ? (
      <p className="text-text-muted">No IP assignments recorded.</p>
    ) : (
      <button
        type="button"
        className="text-accent hover:underline"
        onClick={() => setPage(1)}
      >
        Return to first page
      </button>
    );
  return (
    <>
      <ul aria-label="IP assignments" className="space-y-2">
        {rows.map((row) => (
          <AssignmentRow key={row.id} assignment={row} />
        ))}
      </ul>
      {totalPages > 1 && (
        <PaginationBar
          page={page}
          totalPages={totalPages}
          onPrev={() => setPage(page - 1)}
          onNext={() => setPage(page + 1)}
        />
      )}
    </>
  );
}

export function DeviceAddressHistory({ id }: { id: string }) {
  const [open, setOpen] = useState(false);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <section className="space-y-2 text-xs text-text-secondary">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex items-center gap-1.5 font-medium text-text-primary hover:text-accent"
      >
        <History aria-hidden="true" className="h-3.5 w-3.5 text-text-muted" />
        IP assignment history
        <Chevron aria-hidden="true" className="h-3 w-3" />
      </button>
      {open && <AssignmentList id={id} />}
    </section>
  );
}
