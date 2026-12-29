import { useState } from "react";
import { Td } from "../../components/data-table";
import { AnswerSummary } from "./answer-summary";
import { hostIdentity, scopeLabel, softwareRows } from "./identity";
import type { HostResponse } from "./types";

export function ProductsCell({ host, software = false }: {
  host: HostResponse;
  software?: boolean;
}) {
  const [expanded, setExpanded] = useState(false);
  const identity = hostIdentity(host);
  const items = software ? softwareRows(identity) : [identity.hardware];
  const remaining = items.length - 1;
  return (
    <Td className="text-text-secondary">
      <div className="min-w-44 max-w-64 space-y-1 wrap-anywhere">
        {!items.length && <span className="text-text-muted">Unidentified</span>}
        {(expanded ? items : items.slice(0, 1)).map((answer, i) => (
          <div key={i}>
            <AnswerSummary answer={answer} device={!software} />
            {software && <div className="text-[11px] text-text-muted">{scopeLabel(answer.scope)}</div>}
          </div>
        ))}
        {remaining > 0 && (
          <button type="button" aria-expanded={expanded}
            aria-label={expanded ? "Show fewer products" : `+${remaining} more ${remaining === 1 ? "product" : "products"}`}
            onClick={(event) => {
              event.stopPropagation();
              setExpanded(!expanded);
            }}
            className="cursor-pointer rounded px-1 text-accent hover:bg-accent/10"
          >
            {expanded ? "Show less" : `+${remaining}`}
          </button>
        )}
      </div>
    </Td>
  );
}
