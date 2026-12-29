import { useRef, useState } from "react";
import { ApiError, getErrorMessage, isConflict } from "../../api/errors";
import { useDecideIdentity, type DecisionRequest } from "../../api/hooks/use-host-decisions";
import { useSetHostOS, type HostOSChange } from "../../api/hooks/use-hosts";
import { Button } from "../../components";
import { useAuth } from "../../lib/auth";
import { useCan } from "../../lib/permissions";
import { AnswerSummary } from "./answer-summary";
import { decisionFor, kindName, requestKey, targetFields, unlistedSoftware, type Kind } from "./decision";
import { DecisionForm, type Edit } from "./decision-form";
import { DecisionHistory } from "./decision-history";
import { answerLabel, hostIdentity, scopeLabel, softwareRows, type Answer, type Identity, type Target } from "./identity";
import type { HostResponse } from "./types";

interface Conflict {
  key?: string;
  ids?: string[];
  subject: string;
  kind?: Kind;
}

export function ProductsSection({ hostId, host, readOnly, retry }: {
  hostId: string;
  host: Pick<HostResponse, "identity" | "ip_address" | "ip_vacated" | "os_detected">;
  readOnly?: boolean;
  retry?: () => void;
}) {
  const { signedIn } = useAuth();
  const canDecide = useCan("POST", `/hosts/${hostId}/identity/decisions`) && !readOnly;
  const canSetOS = useCan("PUT", `/hosts/${hostId}/os`) && canDecide;
  const decision = useDecideIdentity(hostId);
  const setOS = useSetHostOS();
  const saving = useRef(false);
  const pending = decision.isPending || setOS.isPending;
  const [history, setHistory] = useState(false);
  const [edit, setEdit] = useState<Edit>();
  const [conflict, setConflict] = useState<Conflict>();
  const [error, setError] = useState("");
  const heading = useRef<HTMLHeadingElement>(null);
  const opener = useRef<HTMLElement | null>(null);
  const identity = hostIdentity(host);
  const { hardware, os } = identity;
  const guess = host.os_detected;
  const current = conflict?.kind === "hardware" ? hardware : conflict?.kind === "os" ? os : undefined;

  function start(kind: Kind, answer?: Answer, suggestion?: Target) {
    opener.current = document.activeElement as HTMLElement;
    setEdit({ kind, answer, suggestion, identity });
    setError("");
  }

  function close() {
    setEdit(undefined);
    setConflict(undefined);
    setError("");
    heading.current?.focus();
  }

  async function save(change: DecisionRequest | HostOSChange) {
    // Mutation state only disables the buttons on the next render.
    if (saving.current) return;
    saving.current = true;
    const request = typeof change === "object" && "action" in change ? change : undefined;
    setError("");
    try {
      if (typeof change === "object" && "action" in change) {
        // A conflict can reveal IDs hidden from identity. Only use them for a
        // deliberate repeat of this target. Never redirect undo to a newer choice.
        const ids = change.action !== "revoke" && conflict?.key === requestKey(change) && conflict.ids;
        await decision.mutateAsync(ids ? { ...change, supersedes: ids } : change);
      } else {
        await setOS.mutateAsync({ hostId, os: change });
      }
      if (edit && request?.action === "revoke") {
        setConflict(undefined);
      } else {
        close();
      }
    } catch (err) {
      if (isConflict(err)) {
        const body = err instanceof ApiError ? err.body as { current_decision_ids?: string[] } : null;
        setConflict({
          kind: request ? request.kind : "os",
          key: request && requestKey(request),
          ids: request?.action === "revoke" ? undefined : body?.current_decision_ids,
          subject: request?.kind ? kindName[request.kind] : request ? "decision" : "OS",
        });
        heading.current?.focus();
      } else {
        setError(getErrorMessage(err, "Could not save the decision."));
      }
    } finally {
      saving.current = false;
    }
  }

  function undo(id: string) {
    void save({ action: "revoke", supersedes: [id] });
  }
  const disabled = pending || !!edit || !!retry;
  const controls = { canDecide, canSetOS, disabled, start, save, undo, identity };

  return (
    <section aria-label="Products" className="space-y-3 text-xs text-text-secondary wrap-anywhere">
      <h3 ref={heading} tabIndex={-1} className="font-medium text-text-primary">Products</h3>
      {!signedIn && <p>Authentication is off. Only bundled catalog products are available. Reasons are hidden.</p>}
      {retry && <div role="alert">
        Could not refresh the current answers. <Button variant="secondary" onClick={retry}>Reload host</Button>
      </div>}
      {conflict && !retry && <p role="alert" className="text-warning">
        The {conflict.subject} changed. Nothing was saved.
        {current && answerLabel(current) && <> The current answer is {answerLabel(current)}.</>}
        {conflict.ids?.length ? ` Saving again would replace ${conflict.ids.length} current ${conflict.ids.length === 1 ? "decision" : "decisions"}.` : ""}
        {" "}Review the answers and history below before deciding again.
      </p>}
      <h4 className="font-medium">Hardware</h4>
      <AnswerRow kind="hardware" answer={hardware} {...controls} />
      <h4 className="font-medium">Operating system</h4>
      <AnswerRow kind="os" answer={os} {...controls} />
      {guess && (guess.name || guess.family) && (
        <p className="text-text-muted">
          Nmap guess · {guess.name || guess.family}
          {guess.confidence != null && <> · {guess.confidence}% match</>}
          {guess.open_and_closed_tcp === false && <> · Missing an open or closed TCP port</>}
        </p>
      )}
      <h4 className="font-medium">Software</h4>
      {!identity.software.length && <p>Unidentified</p>}
      {softwareRows(identity).map((answer, index) => (
        <div key={index} className="space-y-1 border-t border-border pt-2">
          <div className="font-medium">{scopeLabel(answer.scope)}</div>
          <AnswerRow kind="software" answer={answer} {...controls} />
        </div>
      ))}
      {canDecide && host.ip_address && !host.ip_vacated && (
        <Button variant="secondary" disabled={disabled} onClick={() => start("software")}>Add software</Button>
      )}
      {edit && canDecide && (
        <DecisionForm edit={edit} softwareRows={identity.software}
          onUndo={(supersedes) => void save({ action: "revoke", supersedes })}
          signedIn={signedIn} address={host.ip_address} pending={pending} blocked={!!retry}
          onSave={(request) => void save(request)}
          onCancel={() => {
            close();
            requestAnimationFrame(() => opener.current?.focus());
          }} />
      )}
      {error && <p role="alert" className="text-danger">{error}</p>}
      <div>
        <Button variant="ghost" aria-expanded={history} onClick={() => setHistory(!history)}>Decision history</Button>
        {history && <DecisionHistory hostId={hostId} signedIn={signedIn}
          undo={canDecide ? undo : undefined} disabled={disabled} />}
      </div>
    </section>
  );
}

function AnswerRow({ kind, answer, identity, disabled, canDecide, canSetOS, start, save, undo }: {
  kind: Kind;
  answer: Answer;
  identity: Identity;
  disabled: boolean;
  canDecide: boolean;
  canSetOS: boolean;
  start: (kind: Kind, answer: Answer, suggestion?: Target) => void;
  save: (request: DecisionRequest | HostOSChange) => void;
  undo: (id: string) => void;
}) {
  const { os } = identity;
  const scope = answer.scope;
  const context = `${kindName[kind]} · ${scopeLabel(scope)}`;
  function undoButton(id: string, label: string) {
    return <Button variant="ghost" disabled={disabled} aria-label={`Undo ${label} · ${context}`}
      onClick={() => undo(id)}>Undo</Button>;
  }

  const choose = (action: "select" | "reject", target: Target) => {
    if (action === "select" && (kind === "os" ||
      (kind === "software" && unlistedSoftware(identity.software, scope).length))) {
      start(kind, answer, target);
    } else void save(decisionFor(identity, { kind, scope, action, ...targetFields(target) }));
  };
  const reject = (item: Target) => (
    <Button variant="ghost" disabled={disabled} aria-label={`Reject ${item.label} · ${context}`}
      onClick={() => choose("reject", item)}>Reject</Button>
  );
  return (
    <AnswerSummary answer={answer} device={kind === "hardware"} detailed
      undo={canDecide ? undoButton : undefined}
      actions={canDecide && (
        <div className="flex flex-wrap items-center gap-1">
          {kind !== "software" || answer.state === "accepted" ? (
            <Button variant="secondary" disabled={disabled} onClick={() => start(kind, answer)}>
              {answer.state === "accepted" ? "Change" : "Set"} {kindName[kind]}
            </Button>
          ) : null}
          {(answer.state === "accepted" || answer.state === "reported") && (answer.product_id || answer.label) && reject(answer)}
          {answer.state !== "disputed" && answer.decision_ids.length > 0 && (
            <Button variant="ghost" disabled={disabled} aria-label={`Undo ${answerLabel(answer)} · ${context}`} onClick={() =>
              void save({ action: "revoke", supersedes: answer.decision_ids })}>Undo</Button>
          )}
          {kind === "hardware" && (["unknown", "none"] as const).map((action) => (
            <Button key={action} variant="ghost" disabled={disabled || answer.state === action}
              onClick={() => void save(decisionFor(identity, { kind, scope, action }))}>
              {action === "unknown" ? "Unknown" : "None"}
            </Button>
          ))}
          {kind === "os" && canSetOS && (
            os.source === "operator" ? (
              <Button variant="ghost" disabled={disabled} onClick={() => void save("automatic")}>Automatic</Button>
            ) : os.source === "observed" && os.family && (
              <Button variant="ghost" disabled={disabled} onClick={() => void save({
                confirm: true, family: os.family!, name: os.label ?? undefined, version: os.version ?? undefined,
              })}>Confirm OS</Button>
            )
          )}
        </div>
      )}
      suggestionActions={canDecide ? (item) => (
        <div className="flex flex-wrap gap-1">
          <Button variant="secondary" disabled={disabled} aria-label={`Accept ${item.label} · ${context}`}
            onClick={() => choose("select", item)}>Accept</Button>
          {reject(item)}
        </div>
      ) : undefined}
    />
  );
}
