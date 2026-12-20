import { useState } from "react";
import { useHostAddressCandidates } from "../../api/hooks/use-host-address-candidates";
import type { components } from "../../api/types";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { formatAbsoluteTime } from "../../lib/utils";

type Candidate = components["schemas"]["db.HostAddressCandidate"];
type Report = components["schemas"]["db.HostAddressReport"];

const TITLE = "Conflicting MAC reports";

function sameReport(a?: Report, b?: Report) {
  return !!a && !!b && a.run_id === b.run_id && a.observation_kind === b.observation_kind;
}

function ReportLine({ label, report }: { label: string; report?: Report }) {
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

function CandidateRow({ candidate }: { candidate: Candidate }) {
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
          The stored MAC or device link has changed since this comparison.
        </p>
      )}
    </li>
  );
}

// AddressCandidatesSection lists MAC addresses reported for this host's
// address that differ from the one it has. It is read-only, and hidden when
// there is nothing to show on the first page.
export function AddressCandidatesSection({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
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
            {candidates.map((candidate) => (
              <CandidateRow key={candidate.id} candidate={candidate} />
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
