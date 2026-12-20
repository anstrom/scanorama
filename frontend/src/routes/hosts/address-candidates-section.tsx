import { useId, useRef, useState, type FormEvent } from "react";
import { Link } from "@tanstack/react-router";
import { getErrorMessage, isConflict, isNotFound } from "../../api/errors";
import {
  useDecideHostAddressCandidate,
  useHostAddressCandidates,
  type HostAddressCandidateDecision,
} from "../../api/hooks/use-host-address-candidates";
import type { components } from "../../api/types";
import { Button } from "../../components/button";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { useToast } from "../../components/toast-provider";
import { useCan } from "../../lib/permissions";
import { formatAbsoluteTime } from "../../lib/utils";

type Candidate = components["schemas"]["db.HostAddressCandidate"];
type Report = components["schemas"]["db.HostAddressReport"];
type Action = HostAddressCandidateDecision["action"];

const TITLE = "Conflicting MAC reports";

function sameReport(a?: Report, b?: Report) {
  return !!a && !!b && a.run_id === b.run_id && a.observation_kind === b.observation_kind;
}

export function ReportLine({ label, report }: { label: string; report?: Report }) {
  if (!report) return null;
  const { observer_name, observer_kind, observation_kind, observed_at } = report;
  return (
    <>
      <dt className="text-text-muted">{label}</dt>
      <dd>
        <bdi className="text-text-primary">{observer_name || "Unknown observer"}</bdi>
        {observer_kind && !(observer_kind === "server" && observer_name === "Scanorama server") && (
          <span className="text-text-muted"> ({observer_kind})</span>
        )}
        {observation_kind && <span className="capitalize">{" · "}{observation_kind}</span>}
        {observed_at && (
          <>
            {" · "}
            <time dateTime={observed_at}>{formatAbsoluteTime(observed_at)}</time>
          </>
        )}
      </dd>
    </>
  );
}

function Vendor({ name }: { name?: string }) {
  return name ? <bdi className="text-text-primary">{name}</bdi> : <span className="text-text-muted">Unknown</span>;
}

function reportsText(count: number) {
  return count === 1 ? "the 1 reviewed report" : `all ${count} reviewed reports`;
}

function MergePreview({ candidate }: { candidate: Candidate }) {
  const mac = candidate.candidate_mac ?? "the reported MAC";
  const linked = !!candidate.incumbent_device_id;
  return (
    <ul className="list-disc space-y-0.5 pl-4">
      <li>
        Treats <span className="font-mono">{mac}</span> as the same device as this host and
        updates this host’s MAC to it.
      </li>
      <li>
        Accepts {reportsText(candidate.report_count ?? 0)}, with their original observers and times.
      </li>
      <li>
        Keeps this host’s ID, manual settings, {linked ? "confirmed device link " : ""}and other history.
      </li>
      {linked && <li>The linked device also remembers <span className="font-mono">{mac}</span>.</li>}
      <li>Creates no new host or device.</li>
    </ul>
  );
}

function DecisionForm({ hostId, candidate, action, version, onClose }: {
  hostId: string;
  candidate: Candidate;
  action: Action;
  version: string;
  onClose: () => void;
}) {
  const id = useId();
  const { toast } = useToast();
  const { mutateAsync, isPending } = useDecideHostAddressCandidate();
  const sending = useRef(false);
  const [error, setError] = useState("");
  const merge = action === "merge";

  async function submit(event: FormEvent) {
    event.preventDefault();
    // isPending lags a fast double click by one render.
    if (sending.current) return;
    sending.current = true;
    setError("");
    try {
      await mutateAsync({ hostId, candidateId: candidate.id ?? "", action, evidenceVersion: version });
    } catch (err) {
      sending.current = false;
      if (!isConflict(err) && !isNotFound(err)) {
        setError(getErrorMessage(err, "Could not save the decision."));
        return;
      }
      toast.error("This report changed. Check the latest details and choose again.");
      onClose();
      return;
    }
    toast.success(merge ? "Reported MAC merged into this host." : "Report kept separate.");
    onClose();
  }

  return (
    <form
      noValidate
      aria-labelledby={`${id}-title`}
      onSubmit={(event) => void submit(event)}
      className="space-y-2 border-t border-border/60 pt-2"
    >
      <p id={`${id}-title`} className="font-medium text-text-primary">
        {merge ? "Merge this report into this host?" : "Keep this report separate?"}
      </p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-text-muted">Address</dt>
        <dd className="font-mono text-text-primary"><bdi>{candidate.ip_address ?? "—"}</bdi></dd>
        <dt className="text-text-muted">Stored MAC</dt>
        <dd className="font-mono text-text-primary">{candidate.incumbent_mac || "None"}</dd>
        <dt className="text-text-muted">Reported MAC</dt>
        <dd className="font-mono text-text-primary">{candidate.candidate_mac ?? "—"}</dd>
        {merge && (
          <>
            <dt className="text-text-muted">Vendor now</dt>
            <dd><Vendor name={candidate.incumbent_vendor} /></dd>
            <dt className="text-text-muted">Vendor after merge</dt>
            <dd><Vendor name={candidate.merge_vendor} /></dd>
            {candidate.incumbent_device_id && (
              <>
                <dt className="text-text-muted">Device</dt>
                <dd>
                  <Link
                    to="/devices/$id"
                    params={{ id: candidate.incumbent_device_id }}
                    className="text-accent hover:underline"
                  >
                    Linked device
                  </Link>
                </dd>
              </>
            )}
          </>
        )}
      </dl>
      {merge ? (
        <MergePreview candidate={candidate} />
      ) : (
        <p>
          The stored host, its manual settings and its device link stay as they are.
          Scanorama keeps reports of this MAC separate and creates no second host at this address.
          You won’t be asked again about this MAC unless the stored MAC or device link changes.
        </p>
      )}
      {error && <p role="alert" className="text-danger">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" loading={isPending}>
          {merge ? "Confirm merge" : "Confirm keep separate"}
        </Button>
        <Button type="button" variant="secondary" onClick={onClose} disabled={isPending} autoFocus>
          Cancel
        </Button>
      </div>
    </form>
  );
}

function CandidateDecision({ hostId, candidate }: { hostId: string; candidate: Candidate }) {
  // The action and version on screen when the reviewer chose. A refresh that
  // changes the comparison, or withdraws Merge, closes the confirmation
  // instead of updating it.
  const [review, setReview] = useState<"changed" | { action: Action; version: string }>();
  const version = candidate.evidence_version;
  const decidable = !!candidate.id && !!version && !candidate.incumbent_changed;
  const mergeable = decidable && candidate.merge_available === true;
  if (
    review && review !== "changed" &&
    (review.version !== version || !decidable || (review.action === "merge" && !mergeable))
  ) {
    // Discard the old choice even if a future refresh restores its evidence.
    setReview("changed");
    return null;
  }
  if (!decidable) return null;
  if (review && review !== "changed") {
    return (
      <DecisionForm
        hostId={hostId}
        candidate={candidate}
        action={review.action}
        version={review.version}
        onClose={() => setReview(undefined)}
      />
    );
  }
  const mac = candidate.candidate_mac ?? "this MAC";
  return (
    <div className="space-y-2 border-t border-border/60 pt-2">
      {review && (
        <p role="status" className="text-warning">
          This report changed while you were reviewing it. Check the details and choose again.
        </p>
      )}
      {candidate.merge_available === false && (
        <p className="text-text-muted">
          This reported MAC can’t be merged into this host. You can still keep it separate.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        {mergeable && (
          <Button
            variant="secondary"
            aria-label={`Merge ${mac} into this host`}
            onClick={() => setReview({ action: "merge", version })}
          >
            Merge
          </Button>
        )}
        <Button
          variant="secondary"
          aria-label={`Keep ${mac} separate`}
          onClick={() => setReview({ action: "keep_separate", version })}
        >
          Keep separate
        </Button>
      </div>
    </div>
  );
}

function CandidateRow({ hostId, candidate, canDecide }: {
  hostId: string;
  candidate: Candidate;
  canDecide: boolean;
}) {
  const { ip_address, incumbent_mac, candidate_mac, first_report, latest_report } = candidate;
  const count = candidate.report_count ?? 0;
  const single = count <= 1 || sameReport(first_report, latest_report) || !first_report;
  return (
    <li className="space-y-1.5 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <p className="font-mono font-medium text-text-primary">
        <bdi>{ip_address ?? "—"}</bdi>
      </p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-text-muted">Stored MAC at the time</dt>
        <dd className="font-mono">{incumbent_mac || "None"}</dd>
        <dt className="text-text-muted">Reported MAC</dt>
        <dd className="font-mono text-text-primary">{candidate_mac ?? "—"}</dd>
        <dt className="text-text-muted">Reports</dt>
        <dd>{count}</dd>
        {single ? (
          <ReportLine label="Reported by" report={latest_report ?? first_report} />
        ) : (
          <>
            <ReportLine label="First report" report={first_report} />
            <ReportLine label="Latest report" report={latest_report} />
          </>
        )}
      </dl>
      {candidate.incumbent_changed && (
        <p className="text-warning">
          Host identity changed since this comparison.
        </p>
      )}
      {canDecide && <CandidateDecision hostId={hostId} candidate={candidate} />}
    </li>
  );
}

// AddressCandidatesSection lists MAC addresses reported for this host's
// address that differ from the one it has. Reviewers with host write access can keep a
// report separate or merge it when allowed. Hide an empty first page.
export function AddressCandidatesSection({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
  const canDecide = useCan("POST", `/hosts/${hostId}/address-candidates`);
  const { data, isLoading, isError, refetch } = useHostAddressCandidates(hostId, page);
  const candidates = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 0;
  if (!isLoading && !isError && page === 1 && candidates.length === 0) return null;
  return (
    <section aria-label={TITLE} className="mt-5 space-y-2 text-xs text-text-secondary">
      {!isLoading && <h3 className="font-medium text-text-primary">{TITLE}</h3>}
      {isLoading ? (
        <Skeleton className="h-12 w-full" />
      ) : isError ? (
        <p role="alert" className="text-danger">
          Could not load conflicting MAC reports.{" "}
          <button type="button" onClick={() => void refetch()} className="text-accent hover:underline">
            Retry
          </button>
        </p>
      ) : candidates.length === 0 ? (
        <p className="text-text-muted">
          This page has no reports.{" "}
          <button type="button" onClick={() => setPage(1)} className="text-accent hover:underline">
            Return to first page
          </button>
        </p>
      ) : (
        <>
          <p className="text-text-muted">
            These reports are held separately. A different MAC alone does not prove
            that another device took over this address.
          </p>
          <ul className="space-y-2">
            {candidates.map((candidate, index) => (
              <CandidateRow
                key={candidate.id ?? `unavailable-${index}`}
                hostId={hostId}
                candidate={candidate}
                canDecide={canDecide}
              />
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
      )}
    </section>
  );
}
