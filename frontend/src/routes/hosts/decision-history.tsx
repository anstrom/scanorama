import { useState } from "react";
import { useHostDecisions, type Decision } from "../../api/hooks/use-host-decisions";
import { Button, PaginationBar, Skeleton } from "../../components";
import { kindName } from "./decision";
import { catalogNote, releaseLabel, scopeLabel } from "./identity";

function description(row: Decision) {
  if (row.action === "revoke") return "Undo";
  if (!row.kind || !row.scope) return "Private choice";
  const action = { select: "Selected", reject: "Rejected", unknown: "Unknown", none: "None" };
  return [
    kindName[row.kind], action[row.action], row.label, catalogNote(row), row.family, releaseLabel(row),
    row.scope.type === "endpoint" && scopeLabel(row.scope),
  ].filter(Boolean).join(" · ");
}

export function DecisionHistory({ hostId, signedIn, undo, disabled }: {
  hostId: string;
  signedIn: boolean;
  undo?: (id: string) => void;
  disabled: boolean;
}) {
  const [page, setPage] = useState(1);
  const history = useHostDecisions(hostId, page);
  const pages = history.data?.pagination?.total_pages ?? 1;
  const rows = history.data?.data ?? [];
  return (
    <section aria-label="Decision history">
      {history.isLoading ? <Skeleton className="h-8 w-full" /> :
        history.isError ? <p role="alert">Could not load decision history.</p> :
        !rows.length ? <p>No decisions yet.</p> : rows.map((row) => (
          <div key={row.id} className="space-y-1 border-t border-border py-2">
            <p>{description(row)}</p>
            <p className="text-text-muted">
              {row.state && <span>{row.state} · </span>}
              <time dateTime={row.decided_at}>{new Date(row.decided_at).toLocaleString()}</time>
            </p>
            {signedIn && row.reason && <p className="whitespace-pre-wrap">{row.reason}</p>}
            {undo && (row.state === "live" || row.state === "inactive") && (
              <Button variant="secondary" disabled={disabled} onClick={() => undo(row.id)}
                aria-label={`Undo ${description(row)}${row.scope?.type === "host" ? " on Host" : ""} · ${new Date(row.decided_at).toLocaleString()}`}>
                Undo
              </Button>
            )}
          </div>
        ))}
      {(pages > 1 || page > 1) && <PaginationBar page={page} totalPages={pages}
        onPrev={() => setPage(page - 1)} onNext={() => setPage(page + 1)} />}
    </section>
  );
}
