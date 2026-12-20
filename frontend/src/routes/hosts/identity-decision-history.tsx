import { useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useHostIdentityDecisions } from "../../api/hooks/use-host-identity-matches";
import type { components } from "../../api/types";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { formatAbsoluteTime } from "../../lib/utils";
import { ReviewerType } from "./device-decisions";
import { DeviceLabel, IdentityEvidence, Owner } from "./identity-evidence";

// selected is the host this panel shows and other is the host it was compared
// with. Both describe the address and its device before the decision applied.
type Decision = components["schemas"]["db.HostIdentityDecisionRecord"];
type Address = components["schemas"]["db.HostIdentityAddress"];

// Hosts and devices named here may have been deleted since, so every name and
// address is plain text and nothing links to a record.
function Outcome({ decision }: { decision: Decision }) {
  if (decision.action !== "merge") return decision.action ? "Kept separate" : null;
  const device = decision.result_device_name || decision.result_device_id;
  const created = decision.created_device;
  if (!device) return created ? "Merged into a new device" : "Merged";
  return (
    <>
      Merged into {created ? "new device" : "device"}{" "}
      <DeviceLabel id={decision.result_device_id} name={decision.result_device_name} />
    </>
  );
}

function Timestamp({ value }: { value: string }) {
  return <time dateTime={value}>{formatAbsoluteTime(value)}</time>;
}

function AddressAtReview({ label, address }: { label: string; address?: Address }) {
  return (
    <>
      <dt className="text-text-muted">{label}</dt>
      <dd>
        <bdi className="font-mono text-text-primary">{address?.ip_address ?? "—"}</bdi>
        {", "}
        <Owner id={address?.device_id} name={address?.device_name} />
      </dd>
    </>
  );
}

function DecisionRow({ decision }: { decision: Decision }) {
  const { decided_at, superseded_at, selected, other } = decision;
  return (
    <li className="space-y-2 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline justify-between gap-x-2">
        <span className="font-medium text-text-primary">
          <Outcome decision={decision} />
        </span>
        {decided_at && (
          <span className="text-[11px] text-text-muted">
            <Timestamp value={decided_at} />
          </span>
        )}
      </div>
      <div>
        <p className="text-text-muted">Before this decision</p>
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
          <AddressAtReview label="This host" address={selected} />
          <AddressAtReview label="Other host" address={other} />
        </dl>
      </div>
      <IdentityEvidence
        shared={decision.shared}
        differences={decision.differences}
        otherAddress={other?.ip_address}
      />
      <p className="text-[11px] text-text-muted">
        <ReviewerType kind={decision.actor_kind} />
        {superseded_at && <>{" · "}Superseded <Timestamp value={superseded_at} /></>}
      </p>
    </li>
  );
}

function DecisionList({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
  const { data, isLoading, isError, refetch } = useHostIdentityDecisions(hostId, page);
  if (isLoading) return <Skeleton className="h-16 w-full" />;
  if (isError) {
    return (
      <p role="alert" className="text-danger">
        Could not load address decisions.{" "}
        <button type="button" onClick={() => void refetch()} className="text-accent hover:underline">
          Retry
        </button>
      </p>
    );
  }
  const decisions = data?.data ?? [];
  if (decisions.length === 0) {
    return (
      <p className="text-text-muted">
        {page > 1 ? "This page has no decisions." : "No address decisions recorded."}{" "}
        {page > 1 && (
          <button type="button" onClick={() => setPage(1)} className="text-accent hover:underline">
            Return to first page
          </button>
        )}
      </p>
    );
  }
  const totalPages = data?.pagination?.total_pages ?? 0;
  return (
    <>
      <ul aria-label="Address decisions" className="space-y-2">
        {decisions.map((decision) => (
          <DecisionRow key={decision.id} decision={decision} />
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

// IdentityDecisionHistory lists the merge and keep-separate decisions recorded
// for this host's address pairs. It is read-only and loads when opened.
export function IdentityDecisionHistory({ hostId }: { hostId: string }) {
  const [expanded, setExpanded] = useState(false);
  const Chevron = expanded ? ChevronDown : ChevronRight;
  return (
    <div className="mt-4 space-y-2 text-xs text-text-secondary">
      <button
        type="button"
        aria-expanded={expanded}
        className="flex items-center gap-1 text-text-muted hover:text-text-primary"
        onClick={() => setExpanded(!expanded)}
      >
        <Chevron className="h-3 w-3" />
        Address decision history
      </button>
      {expanded && <DecisionList hostId={hostId} />}
    </div>
  );
}
