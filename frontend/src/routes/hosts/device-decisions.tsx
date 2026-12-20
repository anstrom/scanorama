import { useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useDeviceDecisions } from "../../api/hooks/use-devices";
import type { components } from "../../api/types";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";

type Decision = components["schemas"]["db.DeviceDecision"];

const actions = {
  merge: "Merged",
  keep_separate: "Kept separate",
};

const reviewerKinds = {
  api_key: "API key",
  config_key: "Config API key",
  oidc: "OIDC user",
  unauthenticated: "Unauthenticated",
};

export function ReviewerType({ kind }: { kind?: Decision["actor_kind"] }) {
  return <>Reviewer type {kind ? reviewerKinds[kind] : "unknown"}</>;
}

function DecisionRow({ decision }: { decision: Decision }) {
  const { action, actor_kind, decided_at, device_name, device_id, observed_ip } = decision;
  return (
    <li className="space-y-1 py-2 text-xs border-t border-border/50 break-words">
      <div className="flex flex-wrap items-baseline justify-between gap-x-2">
        <span className="font-medium text-text-primary">
          {action && actions[action]}
        </span>
        {decided_at && (
          <time className="text-[11px] text-text-muted" dateTime={decided_at}>
            {new Date(decided_at).toLocaleString()}
          </time>
        )}
      </div>
      <div className="text-text-secondary break-all">
        <span className="font-mono">{observed_ip}</span>
        {" · "}
        Device at review time {device_name || device_id}
        {device_name && device_id && (
          <span title={device_id} className="ml-2 font-mono text-text-muted">
            {device_id.slice(0, 8)}
          </span>
        )}
      </div>
      {decision.confidence_reason && <p>{decision.confidence_reason}</p>}
      <div className="text-[11px] text-text-muted">
        {decision.confidence_score != null && `${decision.confidence_score}% match · `}
        <ReviewerType kind={actor_kind} />
      </div>
    </li>
  );
}

function DecisionHistory({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
  const { data, isLoading, isError, refetch } = useDeviceDecisions(hostId, page);
  if (isLoading) return <Skeleton className="h-12 w-full" />;
  if (isError) {
    return (
      <p role="alert" className="text-xs text-danger">
        Could not load device decisions.{" "}
        <button type="button" className="text-accent hover:underline" onClick={() => void refetch()}>
          Retry
        </button>
      </p>
    );
  }
  if (!data?.data?.length) {
    return <p className="text-xs text-text-muted">No device suggestion decisions recorded.</p>;
  }
  const totalPages = data.pagination?.total_pages ?? 0;
  return (
    <>
      <ul aria-label="Device decisions">
        {data.data.map((decision) => (
          <DecisionRow key={decision.suggestion_id} decision={decision} />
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

export function DeviceDecisions({ hostId }: { hostId: string }) {
  const [expanded, setExpanded] = useState(false);
  const Chevron = expanded ? ChevronDown : ChevronRight;
  return (
    <div className="mt-2 space-y-2">
      <button
        type="button"
        aria-expanded={expanded}
        className="flex items-center gap-1 text-xs text-text-muted hover:text-text-primary"
        onClick={() => setExpanded(!expanded)}
      >
        <Chevron className="h-3 w-3" />
        Suggestion decision history
      </button>
      {expanded && <DecisionHistory hostId={hostId} />}
    </div>
  );
}
