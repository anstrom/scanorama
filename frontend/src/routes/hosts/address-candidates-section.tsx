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

type Report = components["schemas"]["db.HostAddressReport"];
type Candidate = components["schemas"]["db.HostAddressCandidate"];
type Network = components["schemas"]["db.Network"];
type HostSettings = components["schemas"]["handlers.HostResponse"];
type Action = HostAddressCandidateDecision["action"];
type Review = { action: Action; version: string; mac: string };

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

// useDecisionSubmit sends one decision at a time. A changed or missing
// comparison closes the form with a notice; any other error stays inline.
function useDecisionSubmit(onClose: () => void) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useDecideHostAddressCandidate();
  const sending = useRef(false);
  const [error, setError] = useState("");

  async function submit(decision: HostAddressCandidateDecision, done: string) {
    // isPending lags a fast double click by one render.
    if (sending.current) return;
    sending.current = true;
    setError("");
    try {
      await mutateAsync(decision);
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
    toast.success(done);
    onClose();
  }

  return { submit, isPending, error };
}

function DecisionForm({ hostId, candidate, action, version, onClose }: {
  hostId: string;
  candidate: Candidate;
  action: "merge" | "keep_separate";
  version: string;
  onClose: () => void;
}) {
  const id = useId();
  const { submit, isPending, error } = useDecisionSubmit(onClose);
  const merge = action === "merge";

  function onSubmit(event: FormEvent) {
    event.preventDefault();
    void submit(
      { hostId, candidateId: candidate.id ?? "", action, evidenceVersion: version },
      merge ? "Reported MAC merged into this host." : "Report kept separate.",
    );
  }

  return (
    <form
      noValidate
      aria-labelledby={`${id}-title`}
      onSubmit={onSubmit}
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

function ReplaceForm({ hostId, candidate, version, mac, onClose }: {
  hostId: string;
  candidate: Candidate;
  version: string;
  /** The reported MAC on screen when the reviewer chose Replace. */
  mac: string;
  onClose: () => void;
}) {
  const id = useId();
  const { submit, isPending, error } = useDecisionSubmit(onClose);
  const [confirmed, setConfirmed] = useState(false);
  const ip = candidate.ip_address ?? "this address";

  function onSubmit(event: FormEvent) {
    event.preventDefault();
    if (!confirmed) return;
    void submit(
      { hostId, candidateId: candidate.id ?? "", action: "replace", evidenceVersion: version, confirmedMac: mac },
      "Host replaced. This record is now historical.",
    );
  }

  return (
    <form
      noValidate
      aria-labelledby={`${id}-title`}
      onSubmit={onSubmit}
      className="space-y-2 rounded border border-danger/40 bg-danger/5 p-2"
    >
      <p id={`${id}-title`} className="font-medium text-danger">
        Replace this host with a new one at this address?
      </p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-text-muted">Address</dt>
        <dd className="font-mono text-text-primary"><bdi>{candidate.ip_address ?? "—"}</bdi></dd>
        <dt className="text-text-muted">This host’s MAC</dt>
        <dd className="font-mono text-text-primary">{candidate.incumbent_mac || "None"}</dd>
        <dt className="text-text-muted">New host’s MAC</dt>
        <dd className="font-mono text-text-primary">{mac}</dd>
        <dt className="text-text-muted">New host’s vendor</dt>
        <dd><Vendor name={candidate.replace_vendor} /></dd>
      </dl>
      <p className="text-warning">
        A new network card or MAC randomization can change a device’s MAC.
        Replace only if you know a different device now uses this address.
      </p>
      <ul className="list-disc space-y-0.5 pl-4">
        <li>
          Retires this host as a read-only historical record. Its device link, tags, manual
          settings and history stay with it.
        </li>
        <li>
          Creates a new host at <bdi className="font-mono">{ip}</bdi> with MAC{" "}
          <span className="font-mono">{mac}</span>. It starts with unknown status, no device link, and no
          services, history or tags carried over.
        </li>
        <li>Scan opt-outs for this host stay in place.</li>
        <li>
          Keeps {reportsText(candidate.report_count ?? 0)} as evidence for this decision.
          Neither host gains new sightings.
        </li>
      </ul>
      <label className="flex items-start gap-2 text-text-primary">
        <input
          type="checkbox"
          checked={confirmed}
          disabled={isPending}
          onChange={(event) => setConfirmed(event.target.checked)}
          className="mt-0.5"
        />
        <span>
          I confirm that <span className="font-mono">{mac}</span> is a new device now using{" "}
          <bdi className="font-mono">{ip}</bdi>.
        </span>
      </label>
      {error && <p role="alert" className="text-danger">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" variant="danger" loading={isPending} disabled={!confirmed}>
          Confirm replace
        </Button>
        <Button type="button" variant="secondary" onClick={onClose} disabled={isPending} autoFocus>
          Cancel
        </Button>
      </div>
    </form>
  );
}

function CandidateDecision({ hostId, candidate }: { hostId: string; candidate: Candidate }) {
  // The action, version and reported MAC on screen when the reviewer chose.
  // A refresh that changes any of them, or withdraws the action, closes the
  // confirmation instead of updating it.
  const [review, setReview] = useState<"changed" | Review>();
  const version = candidate.evidence_version;
  const reported = candidate.candidate_mac ?? "";
  const decidable = !!candidate.id && !!version && !candidate.incumbent_changed;
  const mergeable = decidable && candidate.merge_available === true;
  const replaceable = decidable && candidate.replace_available === true && !!reported;
  if (
    review && review !== "changed" && (
      review.version !== version || review.mac !== reported || !decidable ||
      (review.action === "merge" && !mergeable) ||
      (review.action === "replace" && !replaceable)
    )
  ) {
    // Discard the old choice even if a future refresh restores its evidence.
    setReview("changed");
    return null;
  }
  if (!decidable) return null;
  if (review && review !== "changed") {
    const close = () => setReview(undefined);
    return review.action === "replace" ? (
      <ReplaceForm
        hostId={hostId}
        candidate={candidate}
        version={review.version}
        mac={review.mac}
        onClose={close}
      />
    ) : (
      <DecisionForm
        hostId={hostId}
        candidate={candidate}
        action={review.action}
        version={review.version}
        onClose={close}
      />
    );
  }
  const choose = (action: Action) => setReview({ action, version, mac: reported });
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
            onClick={() => choose("merge")}
          >
            Merge
          </Button>
        )}
        {replaceable && (
          <Button
            variant="secondary"
            aria-label={`Replace this host with a new host for ${mac}`}
            onClick={() => choose("replace")}
          >
            Replace
          </Button>
        )}
        <Button
          variant="secondary"
          aria-label={`Keep ${mac} separate`}
          onClick={() => choose("keep_separate")}
        >
          Keep separate
        </Button>
      </div>
    </div>
  );
}

// Sightings shows a first and latest report, or one line when both are the
// same sighting (same run and observation kind) or only one is known.
function Sightings({ first, latest, single, labels }: {
  first?: Report;
  latest?: Report;
  single?: boolean;
  labels: { one: string; first: string; latest: string };
}) {
  if (single || !first || !latest || sameReport(first, latest)) {
    return <ReportLine label={labels.one} report={latest ?? first} />;
  }
  return (
    <>
      <ReportLine label={labels.first} report={first} />
      <ReportLine label={labels.latest} report={latest} />
    </>
  );
}

const SIDE = "min-w-0 space-y-0.5 rounded bg-surface p-2";

function StoredSide({ candidate }: { candidate: Candidate }) {
  const { incumbent_mac, incumbent_changed, incumbent_first_report, incumbent_latest_report } = candidate;
  const known = !!(incumbent_first_report || incumbent_latest_report);
  let fallback = "";
  if (incumbent_changed) fallback = "Sightings unavailable after an identity change.";
  else if (!incumbent_mac) fallback = "No stored MAC to compare.";
  else if (!known) fallback = "No matching sighting available.";
  return (
    <dl aria-label="Stored MAC evidence" className={SIDE}>
      <dt className="text-text-muted">Stored MAC at the time</dt>
      <dd className="font-mono text-text-primary">{incumbent_mac || "None"}</dd>
      {fallback ? (
        <>
          <dt className="text-text-muted">Accepted sightings</dt>
          <dd className="text-text-muted">{fallback}</dd>
        </>
      ) : (
        <Sightings
          first={incumbent_first_report}
          latest={incumbent_latest_report}
          labels={{ one: "Accepted sighting", first: "First accepted", latest: "Latest accepted" }}
        />
      )}
    </dl>
  );
}

function ReportedSide({ candidate }: { candidate: Candidate }) {
  const { candidate_mac, first_report, latest_report } = candidate;
  const count = candidate.report_count ?? 0;
  return (
    <dl aria-label="Reported MAC evidence" className={SIDE}>
      <dt className="text-text-muted">Reported MAC</dt>
      <dd className="font-mono text-text-primary">{candidate_mac ?? "—"}</dd>
      <dt className="text-text-muted">Reports</dt>
      <dd>{count}</dd>
      {first_report || latest_report ? (
        <Sightings
          first={first_report}
          latest={latest_report}
          single={count <= 1}
          labels={{ one: "Reported by", first: "First report", latest: "Latest report" }}
        />
      ) : (
        <>
          <dt className="text-text-muted">Reported by</dt>
          <dd className="text-text-muted">Unknown</dd>
        </>
      )}
    </dl>
  );
}

function CandidateRow({ hostId, candidate, canDecide }: {
  hostId: string;
  candidate: Candidate;
  canDecide: boolean;
}) {
  return (
    <li className="@container space-y-1.5 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <p className="font-mono font-medium text-text-primary">
        <bdi>{candidate.ip_address ?? "—"}</bdi>
      </p>
      <div className="grid gap-2 @xs:grid-cols-2">
        <StoredSide candidate={candidate} />
        <ReportedSide candidate={candidate} />
      </div>
      {candidate.incumbent_changed && (
        <p className="text-warning">
          Host identity changed since this comparison.
        </p>
      )}
      {canDecide && <CandidateDecision hostId={hostId} candidate={candidate} />}
    </li>
  );
}

const MAX_NETWORKS = 3;

function networkList(networks: Network[]) {
  if (networks.length === 0) return "None registered";
  const shown = networks.slice(0, MAX_NETWORKS).map((n) => (n.name ? `${n.cidr} (${n.name})` : n.cidr));
  const more = networks.length - MAX_NETWORKS;
  return shown.join(", ") + (more > 0 ? ` and ${more} more` : "");
}

function manualOS(host: HostSettings) {
  const name = host.os_name || host.os_family || host.os || "";
  const version = host.os_version_detail;
  return version && !name.includes(version) ? `${name} ${version}`.trim() : name;
}

function scanOptOut(host: HostSettings) {
  if (host.ignore_scanning) return "Excluded from automatic scans";
  if (host.exclude_scheduled_scans) return "Excluded from scheduled scans";
  return "";
}

// Reuse the panel’s current settings once for the whole page of comparisons.
function CurrentContext({ host, networks }: { host?: HostSettings; networks?: Network[] }) {
  if (!host && !networks) return null;
  const os = host?.os_source === "manual" ? manualOS(host) : "";
  const type = host?.device_type_source === "manual" ? host.device_type?.replaceAll("_", " ") : "";
  const tags = host?.tags ?? [];
  const optOut = host ? scanOptOut(host) : "";
  return (
    <div className="space-y-1 rounded border border-border/60 p-2">
      <p className="font-medium text-text-primary">Current host settings</p>
      <p className="text-text-muted">These settings may have changed since the reports arrived.</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 [overflow-wrap:anywhere]">
        {networks && (
          <>
            <dt className="text-text-muted">Networks</dt>
            <dd className="font-mono">{networkList(networks)}</dd>
          </>
        )}
        {host && (
          <>
            <dt className="text-text-muted">Device</dt>
            <dd>
              {host.device_id ? (
                <Link to="/devices/$id" params={{ id: host.device_id }} className="text-accent hover:underline">
                  <bdi>{host.device_name || "Linked device"}</bdi>
                </Link>
              ) : (
                <span className="text-text-muted">None</span>
              )}
            </dd>
          </>
        )}
        {host?.custom_name && (
          <>
            <dt className="text-text-muted">Custom label</dt>
            <dd><bdi className="text-text-primary">{host.custom_name}</bdi></dd>
          </>
        )}
        {tags.length > 0 && (
          <>
            <dt className="text-text-muted">Tags</dt>
            <dd>{tags.join(", ")}</dd>
          </>
        )}
        {os && (
          <>
            <dt className="text-text-muted">Manual OS</dt>
            <dd>{os}</dd>
          </>
        )}
        {type && (
          <>
            <dt className="text-text-muted">Manual type</dt>
            <dd className="capitalize">{type}</dd>
          </>
        )}
        {optOut && (
          <>
            <dt className="text-text-muted">Scans</dt>
            <dd>{optOut}</dd>
          </>
        )}
      </dl>
    </div>
  );
}

// AddressCandidatesSection lists MAC addresses reported for this host's
// address that differ from the one it has. Reviewers with host write access can keep a
// report separate, or merge it or replace the host with a new one when allowed. Hide an empty first page.
// The host panel passes the host and networks it has loaded as shared current context.
export function AddressCandidatesSection({ hostId, host, networks }: {
  hostId: string;
  /** The host's loaded details; omit until they have loaded. */
  host?: HostSettings;
  /** The host's loaded network memberships. */
  networks?: Network[];
}) {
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
          <CurrentContext host={host} networks={networks} />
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
