import { useId, useState, type FormEvent } from "react";
import { Link } from "@tanstack/react-router";
import { getErrorMessage, isConflict, isNotFound } from "../../api/errors";
import {
  useDecideHostIdentityMatch,
  useHostIdentityMatches,
  type HostIdentityDecision,
} from "../../api/hooks/use-host-identity-matches";
import type { components } from "../../api/types";
import { Button } from "../../components/button";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { useToast } from "../../components/toast-provider";
import { useCan } from "../../lib/permissions";
import { formatRelativeTime } from "../../lib/utils";

// selected_* describes the host this panel shows; the rest, the other host.
type Match = components["schemas"]["db.HostIdentityMatch"];
type Action = HostIdentityDecision["action"];
type Evidence = components["schemas"]["db.HostIdentityEvidence"];

const labels = {
  mac: "MAC address",
  name: "name",
  ssh_key: "SSH key fingerprint",
  certificate_metadata: "certificate metadata",
};

function Values({ values }: { values?: string[] }) {
  return values?.map((value) => (
    <bdi key={value} className="block font-mono text-text-primary">{value}</bdi>
  ));
}

function Difference({ evidence, address }: { evidence: Evidence; address?: string }) {
  const { kind, values, other_values } = evidence;
  if (!values?.length || !other_values?.length) return null;
  return (
    <div className="border-t border-border/60 pt-2">
      <p className="font-medium first-letter:uppercase">{kind && labels[kind]} differs</p>
      <dl className="mt-1 grid grid-cols-2 gap-x-3">
        <div>
          <dt className="text-text-muted">This host</dt>
          <dd><Values values={values} /></dd>
        </div>
        <div>
          <dt className="text-text-muted">{address ?? "Other host"}</dt>
          <dd><Values values={other_values} /></dd>
        </div>
      </dl>
    </div>
  );
}

function SeenAt({ label, value }: { label: string; value?: string }) {
  if (!value) return null;
  return (
    <span>
      {label}{" "}
      <time dateTime={value} title={new Date(value).toLocaleString()}>
        {formatRelativeTime(value)}
      </time>
    </span>
  );
}

const DEVICE_NAME_MAX = 255;

function Owner({ id, name }: { id?: string; name?: string }) {
  if (!id) return <span className="text-text-muted">no device</span>;
  return <>device <bdi className="text-text-primary">{name || id}</bdi></>;
}

function DecisionForm({ hostId, match, action, onClose }: {
  hostId: string;
  match: Match;
  action: Action;
  onClose: () => void;
}) {
  const id = useId();
  const { toast } = useToast();
  const { mutateAsync, isPending } = useDecideHostIdentityMatch();
  const [name, setName] = useState("");
  const [error, setError] = useState("");
  const merge = action === "merge";
  const ownerName = match.selected_device_id
    ? match.selected_device_name || match.selected_device_id
    : match.device_name || match.device_id;
  const needsName = merge && !ownerName;
  const title = merge ? "Merge these addresses?" : "Keep these addresses separate?";

  async function submit(event: FormEvent) {
    event.preventDefault();
    const deviceName = name.trim();
    if (needsName && !deviceName) {
      setError("Enter a name for the new device.");
      return;
    }
    setError("");
    try {
      await mutateAsync({
        hostId,
        otherId: match.host_id ?? "",
        action,
        evidenceVersion: match.evidence_version ?? "",
        deviceName: needsName ? deviceName : undefined,
      });
    } catch (err) {
      if (!isConflict(err) && !isNotFound(err)) {
        setError(getErrorMessage(err, "Could not save the decision."));
        return;
      }
      toast.error("This comparison changed. Check the latest details and choose again.");
      onClose();
      return;
    }
    toast.success(merge ? "Addresses merged." : "Addresses kept separate.");
    onClose();
  }

  return (
    <form
      noValidate
      aria-labelledby={`${id}-title`}
      onSubmit={(event) => void submit(event)}
      className="space-y-2 border-t border-border/60 pt-2"
    >
      <p id={`${id}-title`} className="font-medium text-text-primary">{title}</p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        <dt className="text-text-muted">This host</dt>
        <dd>
          <bdi className="font-mono text-text-primary">{match.selected_ip_address ?? "—"}</bdi>
          {", "}
          <Owner id={match.selected_device_id} name={match.selected_device_name} />
        </dd>
        <dt className="text-text-muted">Other host</dt>
        <dd>
          <bdi className="font-mono text-text-primary">{match.ip_address ?? "—"}</bdi>
          {", "}
          <Owner id={match.device_id} name={match.device_name} />
        </dd>
      </dl>
      <p>
        {!merge
          ? "Device links stay as they are. This pair stays hidden until it shares a new kind of evidence, a new MAC address or a new SSH key."
          : needsName
            ? "Neither address belongs to a device. A new device will own both."
            : <>Both addresses will belong to <bdi>{ownerName}</bdi>. No existing device link is replaced.</>}
      </p>
      {needsName && (
        <div className="space-y-1">
          <label htmlFor={`${id}-name`} className="block font-medium text-text-primary">
            New device name
          </label>
          <input
            id={`${id}-name`}
            type="text"
            value={name}
            onChange={(event) => setName(event.target.value)}
            maxLength={DEVICE_NAME_MAX}
            aria-invalid={!!error && !name.trim()}
            aria-describedby={error ? `${id}-error` : undefined}
            autoFocus
            className="w-full rounded border border-border bg-surface px-2 py-1 text-text-primary focus:outline-none focus:ring-2 focus:ring-accent/50"
          />
        </div>
      )}
      {error && <p id={`${id}-error`} role="alert" className="text-danger">{error}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" loading={isPending}>
          {merge ? "Confirm merge" : "Confirm keep separate"}
        </Button>
        <Button
          type="button"
          variant="secondary"
          onClick={onClose}
          disabled={isPending}
          autoFocus={!needsName}
        >
          Cancel
        </Button>
      </div>
    </form>
  );
}

function MatchDecision({ hostId, match }: { hostId: string; match: Match }) {
  // The version on screen when the reviewer chose an action. A refresh that
  // changes the comparison withdraws the confirmation instead of updating it.
  const [review, setReview] = useState<"changed" | { action: Action; version: string }>();
  const version = match.evidence_version;
  if (review && review !== "changed" && review.version !== version) {
    // Discard the old action even if a future refresh restores its evidence.
    setReview("changed");
    return null;
  }
  if (!match.host_id || !version) return null;
  if (review && review !== "changed") {
    return (
      <DecisionForm
        hostId={hostId}
        match={match}
        action={review.action}
        onClose={() => setReview(undefined)}
      />
    );
  }
  const bothLinked = !!match.selected_device_id && !!match.device_id;
  const address = match.ip_address ?? "the other host";
  return (
    <div className="space-y-2 border-t border-border/60 pt-2">
      {review && (
        <p role="status" className="text-warning">
          This comparison changed while you were reviewing it. Check the details and choose again.
        </p>
      )}
      {bothLinked && (
        <p className="text-text-muted">
          Both addresses already belong to a device, so they cannot be merged.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        {!bothLinked && (
          <Button
            variant="secondary"
            aria-label={`Merge with ${address}`}
            onClick={() => setReview({ action: "merge", version })}
          >
            Merge
          </Button>
        )}
        <Button
          variant="secondary"
          aria-label={`Keep separate from ${address}`}
          onClick={() => setReview({ action: "keep_separate", version })}
        >
          Keep separate
        </Button>
      </div>
    </div>
  );
}

function MatchRow({ hostId, match, canDecide }: {
  hostId: string;
  match: Match;
  canDecide: boolean;
}) {
  const { host_id, ip_address, hostname, device_id, device_name } = match;
  return (
    <li className="space-y-2 rounded border border-border p-3 [overflow-wrap:anywhere]">
      <div>
        <div className="flex flex-wrap items-baseline gap-x-2">
          <Link
            from="/hosts"
            to="/hosts"
            search={(prev) => ({ ...prev, hostId: host_id, certPort: undefined })}
            resetScroll={false}
            className="font-mono font-medium text-accent hover:underline"
          >
            {ip_address}
          </Link>
          {hostname && <bdi>{hostname}</bdi>}
        </div>
        {device_id && (
          <p>
            Device{" "}
            <Link to="/devices/$id" params={{ id: device_id }} className="text-accent hover:underline">
              {device_name || device_id}
            </Link>
          </p>
        )}
        <div className="mt-1 flex flex-wrap gap-x-3 text-[11px] text-text-muted">
          <SeenAt label="First seen" value={match.first_seen} />
          <SeenAt label="Last seen" value={match.last_seen} />
        </div>
      </div>
      <dl className="space-y-1">
        {match.shared?.map(({ kind, values }) => (
          <div key={kind}>
            <dt className="text-text-muted">Shared {kind && labels[kind]}</dt>
            <dd><Values values={values} /></dd>
          </div>
        ))}
      </dl>
      {match.differences?.map((evidence) => (
        <Difference key={evidence.kind} evidence={evidence} address={ip_address} />
      ))}
      {canDecide && <MatchDecision hostId={hostId} match={match} />}
    </li>
  );
}

export function IdentityMatchesSection({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
  const canDecide = useCan("POST", `/hosts/${hostId}/identity-matches`);
  const { data, isLoading, isError, refetch } = useHostIdentityMatches(hostId, page);
  const matches = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 0;
  return (
    <section aria-label="Shared identity evidence" className="mt-5 space-y-2 text-xs text-text-secondary">
      <h3 className="font-medium text-text-primary">Shared identity evidence</h3>
      {isLoading ? (
        <Skeleton className="h-16 w-full" />
      ) : isError ? (
        <p role="alert" className="text-danger">
          Could not compare host identities.{" "}
          <button type="button" onClick={() => void refetch()} className="text-accent hover:underline">
            Retry
          </button>
        </p>
      ) : matches.length === 0 ? (
        <p className="text-text-muted">
          {page > 1 ? "This page has no matches." : "No matches to review."}{" "}
          {page > 1 && (
            <button type="button" onClick={() => setPage(1)} className="text-accent hover:underline">
              Return to first page
            </button>
          )}
        </p>
      ) : (
        <>
          <p className="text-text-muted">
            Different devices can share these details. No hosts are linked automatically.
          </p>
          <ul className="space-y-2">
            {matches.map((match) => (
              <MatchRow key={match.host_id} hostId={hostId} match={match} canDecide={canDecide} />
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
