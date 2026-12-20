import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useHostIdentityMatches } from "../../api/hooks/use-host-identity-matches";
import type { components } from "../../api/types";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { formatRelativeTime } from "../../lib/utils";

type Match = components["schemas"]["db.HostIdentityMatch"];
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

function MatchRow({ match }: { match: Match }) {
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
    </li>
  );
}

export function IdentityMatchesSection({ hostId }: { hostId: string }) {
  const [page, setPage] = useState(1);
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
            {matches.map((match) => <MatchRow key={match.host_id} match={match} />)}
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
