import { useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useHostAddressDecisions } from "../../api/hooks/use-host-address-candidates";
import type { components } from "../../api/types";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { formatAbsoluteTime } from "../../lib/utils";
import { ReportLine } from "./address-candidates-section";
import { ReviewerType } from "./device-decisions";

type Decision = components["schemas"]["db.HostAddressDecisionRecord"];

const TITLE = "MAC decision history";

const actions: Record<NonNullable<Decision["action"]>, string> = {
  keep_separate: "Kept separate",
  merge: "Merged into this host",
  replace: "Replaced this host at the address",
};

// Each record is a snapshot taken when the decision was made. The device or
// replacement host may have been deleted or replaced since, so they are plain
// text and nothing links to a record.
function DecisionRow({ decision }: { decision: Decision }) {
  const { action, ip_address, incumbent_mac, candidate_mac, incumbent_device_id, decided_at } = decision;
  return (
    <li className="space-y-1.5 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-baseline justify-between gap-x-2">
        <span className="font-medium text-text-primary">{action ? actions[action] : "Unknown decision"}</span>
        {decided_at && (
          <span className="text-[11px] text-text-muted">
            Decided <time dateTime={decided_at}>{formatAbsoluteTime(decided_at)}</time>
          </span>
        )}
      </div>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-text-muted">Address</dt>
        <dd className="font-mono text-text-primary"><bdi>{ip_address ?? "—"}</bdi></dd>
        <dt className="text-text-muted">Stored MAC at the time</dt>
        <dd className="font-mono">{incumbent_mac || "Unknown"}</dd>
        <dt className="text-text-muted">Reported MAC</dt>
        <dd className="font-mono text-text-primary">{candidate_mac || "—"}</dd>
        {incumbent_device_id && (
          <>
            <dt className="text-text-muted">Device at the time</dt>
            <dd className="font-mono">{incumbent_device_id}</dd>
          </>
        )}
        {decision.replacement_host_id && (
          <>
            <dt className="text-text-muted">New host at the time</dt>
            <dd className="font-mono">{decision.replacement_host_id}</dd>
          </>
        )}
        <ReportLine label="Reported by" report={decision.report} />
      </dl>
      <p className="text-[11px] text-text-muted">
        <ReviewerType kind={decision.actor_kind} />
      </p>
    </li>
  );
}

function DecisionList({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
  const { data, isLoading, isError, refetch } = useHostAddressDecisions(hostId, page);
  if (isLoading) return <Skeleton className="h-16 w-full" />;
  if (isError) {
    return (
      <p role="alert" className="text-danger">
        Could not load MAC decisions.{" "}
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
        {page > 1 ? "This page has no decisions." : "No MAC decisions recorded."}{" "}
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
      <ul aria-label="MAC decisions" className="space-y-2">
        {decisions.map((decision, index) => (
          <DecisionRow key={decision.candidate_id ?? index} decision={decision} />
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

// AddressDecisionHistory lists the decisions recorded on conflicting MAC
// reports for this host's address. These are separate from decisions between
// two hosts' addresses. It is read-only and loads when opened.
export function AddressDecisionHistory({ hostId }: { hostId: string }) {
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
        {TITLE}
      </button>
      {expanded && <DecisionList hostId={hostId} />}
    </div>
  );
}
