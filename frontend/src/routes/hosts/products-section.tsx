import { useRef, useState, type ReactNode } from "react";
import { ApiError, getErrorMessage, isConflict } from "../../api/errors";
import { useDecideIdentity, type DecisionRequest } from "../../api/hooks/use-host-decisions";
import { useSetHostOS, type HostOSChange } from "../../api/hooks/use-hosts";
import { Button } from "../../components";
import { Diagnostics } from "../products/rule-results";
import { useAuth } from "../../lib/auth";
import { useCan } from "../../lib/permissions";
import { ChevronDown, ChevronRight } from "lucide-react";
import { HostSection } from "./host-section";
import { AnswerSummary } from "./answer-summary";
import { decisionFor, kindName, requestKey, targetFields, type EditableKind } from "./decision";
import { DecisionForm, type Edit } from "./decision-form";
import { DecisionHistory } from "./decision-history";
import { HostType } from "./host-type";
import { isClusterAddress, answerLabel, releaseLabel, typeLabel, hostIdentity, scopeLabel, type Answer, type Identity, type Target } from "./identity";
import type { HostResponse } from "./types";

interface Conflict {
  key?: string;
  ids?: string[];
  subject: string;
  kind?: DecisionRequest["kind"];
}

export function ProductsSection({ hostId, host, readOnly, retry, typeEditor, children, technicalDetails, showCertificate }: {
  hostId: string;
  host: Pick<HostResponse, "identity" | "address_identity" | "kubernetes_role" | "os_applicability" | "ip_address" | "ip_vacated" | "os_detected" | "mac_address" | "vendor" | "device_type">;
  showCertificate?: boolean;
  typeEditor?: ReactNode;
  children?: ReactNode;
  technicalDetails?: ReactNode;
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
  const [active, setActive] = useState<EditableKind | "software" | "type">();
  const [history, setHistory] = useState(false);
  const [edit, setEdit] = useState<Edit>();
  const [conflict, setConflict] = useState<Conflict>();
  const [error, setError] = useState("");
  const heading = useRef<HTMLHeadingElement>(null);
  const opener = useRef<HTMLElement | null>(null);
  const summary = hostIdentity(host);
  // Edit and undo only decisions made on the open address.
  const identity = host.address_identity ?? summary;
  const { hardware, os } = identity;
  const osGuess = summary.os.shown;
  const omitOS = host.os_applicability === "embedded" && !osGuess;
  const raw = host.os_detected;
  const detectedOS = os.state === "accepted" && os.label && (raw?.name || raw?.family) === os.family
    ? undefined : raw;
  const current = conflict?.kind === "hardware" ? hardware : conflict?.kind === "os" ? os : undefined;

  function start(kind: EditableKind, answer: Answer, suggestion?: Target) {
    opener.current = document.activeElement as HTMLElement;
    setActive(kind);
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
      close();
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
  const software = identity.software;
  const address = isClusterAddress(host);
  const device = summary.hardware.shown;
  const names = [...new Set(software.flatMap((item) => {
    const guess = item.shown;
    return guess ? [guess.label] : [];
  }))];
  const editor = edit && canDecide && (
    <DecisionForm edit={edit}
      signedIn={signedIn} pending={pending} blocked={!!retry}
      onSave={(request) => void save(request)}
      onCancel={() => {
        close();
        requestAnimationFrame(() => opener.current?.focus());
      }} />
  );

  function row(key: EditableKind | "software" | "type", label: string, value: string | undefined, content: ReactNode, muted = false) {
    const open = active === key;
    const Chevron = open ? ChevronDown : ChevronRight;
    const fullValue = key === "software" ? names.join(", ") : value;
    return (
      <div className="border-t border-border">
        <button type="button" aria-label={`${label} ${fullValue || "—"}`}
          aria-expanded={open} onClick={() => setActive(open ? undefined : key)}
          className="grid w-full grid-cols-[4.5rem_minmax(0,1fr)_auto] items-center gap-2 py-2.5 text-left hover:bg-surface-raised">
          <span className="text-text-muted">{label}</span>
          <span title={fullValue}
            className={muted || !value ? "truncate text-text-muted" : "truncate text-sm text-text-primary"}>
            {key === "type" ? <HostType type={host.device_type} /> : value || "—"}
            {key === "software" && names.length > 2 && <span className="text-text-muted"> +{names.length - 2}</span>}
          </span>
          <Chevron aria-hidden className="size-4 text-text-muted" />
        </button>
        <div hidden={!open} className={rowDetails}>
          {open && key === "os" && host.address_identity && osGuess &&
            (osGuess.source !== os.shown?.source || osGuess.label !== os.shown?.label) &&
            <p>{explanation(summary.os, osGuess, key)}</p>}
          {open && host.address_identity && <p className="text-text-muted">For {host.ip_address}</p>}
          {(open || key === "type") && content}
          {edit?.kind === key && editor}
        </div>
      </div>
    );
  }

  return (
    <section aria-label="Products" className="text-xs text-text-secondary wrap-anywhere">
      <h3 ref={heading} tabIndex={-1} className="sr-only">Products</h3>
      <Diagnostics items={identity.diagnostics ?? []} />
      {retry && <div role="alert">
        Could not refresh the current answers. <Button variant="secondary" onClick={retry}>Reload host</Button>
      </div>}
      {conflict && !retry && <p role="alert" className="text-warning">
        The {conflict.subject} changed. Nothing was saved.
        {current && answerLabel(current) && <> The current answer is {answerLabel(current)}.</>}
        {conflict.ids?.length ? ` Saving again would replace ${conflict.ids.length} current ${conflict.ids.length === 1 ? "decision" : "decisions"}.` : ""}
        {" "}Review the answers and history below before deciding again.
      </p>}
      {edit && active !== edit.kind && (
        <p role="status" className="py-1 text-text-muted">
          Open {edit.kind === "hardware" ? "Device" : "OS"} to finish your draft.
        </p>
      )}
      {!address && row("hardware", "Device", device?.label,
        <AnswerRow kind="hardware" answer={hardware} {...controls} />, device?.state === "description")}
      {row("type", "Type", typeLabel(host.device_type), typeEditor, typeLabel(host.device_type) === "—")}
      {!address && (omitOS ? canDecide && (
        <div className="border-t border-border">
          <div className="grid grid-cols-[4.5rem_minmax(0,1fr)] items-center gap-2 py-1">
            <span className="text-text-muted">OS</span>
            <Button variant="ghost" className="-ml-3 justify-self-start" disabled={disabled}
              onClick={() => start("os", os)}>Set OS</Button>
          </div>
          {edit?.kind === "os" && <div className={rowDetails}>{editor}</div>}
        </div>
      ) : row("os", "OS", osGuess?.label, <AnswerRow kind="os" answer={os} {...controls} />))}
      {row("software", "Software", names.slice(0, 2).join(", "), <>
        {!software.length && <p>No software detected yet.</p>}
        {!!software.length && (
          <ul className="space-y-2">
            {software.map((answer, index) => {
              const { scope, shown } = answer;
              const port = scope.type === "endpoint" ? `${scope.port}/${scope.transport}` : undefined;
              return (
                <li key={index}>
                  <p className="font-medium">
                    {[shown?.label ?? "—", releaseLabel(answer), port].filter(Boolean).join(" · ")}
                  </p>
                  {shown?.source === "operator" && <p>You chose this.</p>}
                  {shown?.source === "roon.discovery" && <p>The server answered through Roon discovery.</p>}
                  {answer.state === "accepted" && answer.support === "ended" && <p className="text-warning">Support ended</p>}
                </li>
              );
            })}
          </ul>
        )}
      </>)}
      <div className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-2 border-t border-border py-2.5">
        <span className="text-text-muted">MAC</span>
        <span className="font-mono">{host.mac_address || "—"} <span className="font-sans text-text-muted">{host.vendor}</span></span>
      </div>
      {error && <p role="alert" className="text-danger">{error}</p>}
      {children}
      <HostSection label="Technical details and decision history" initiallyOpen={showCertificate}>
        {!signedIn && <p>Authentication is off. Only bundled catalog products are available. Reasons are hidden.</p>}
        {!address && <>
        <section>
          <h4 className="font-medium">Device</h4>
          <AnswerRow kind="hardware" answer={hardware} detailed {...controls} />
        </section>
        {(!omitOS || detectedOS || os.rejected.length > 0) && <section>
          <h4 className="font-medium">Operating system</h4>
          {(!omitOS || os.rejected.length > 0) && <AnswerRow kind="os" answer={os} detailed {...controls} />}
          {detectedOS && (detectedOS.name || detectedOS.family) && (
            <p className="text-text-muted">
              Nmap guess · {detectedOS.name || detectedOS.family}
              {detectedOS.confidence != null && <> · {detectedOS.confidence}% match</>}
              {detectedOS.open_and_closed_tcp === false && <> · Missing an open or closed TCP port</>}
            </p>
          )}
        </section>}
        </>}
        {software.map((answer, index) => (
          <section key={index}>
            <h4 className="font-medium">Software · {scopeLabel(answer.scope)}</h4>
            <AnswerSummary answer={answer} detailed />
          </section>
        ))}
        <div>
          <Button variant="secondary" aria-expanded={history} onClick={() => setHistory(!history)}>Decision history</Button>
          {history && <DecisionHistory hostId={hostId} signedIn={signedIn}
            undo={canDecide ? undo : undefined} disabled={disabled} />}
        </div>
        {technicalDetails}
      </HostSection>
    </section>
  );
}

/** The box below an opened row. */
const rowDetails = "mb-2 space-y-2 rounded-md border border-border bg-surface-raised/40 p-2.5 sm:ml-8";

function explanation(answer: Answer, guess: Answer["shown"], kind: EditableKind) {
  if (answer.state === "unknown") return "You marked this as unknown.";
  if (!guess) return "We don’t know yet.";
  if (guess.source === "operator") return "You chose this.";
  if (kind === "os" && answer.source === "catalog") {
    return "The catalog lists this operating system for the identified hardware.";
  }
  if (guess.state === "description") return "We know the maker, but not the model.";
  const evidence = guess;
  const seen = evidence.observed_at && new Date(evidence.observed_at).toDateString() === new Date().toDateString()
    ? " Seen today." : "";
  if (kind === "os" && (guess.source === "mdns.device" || guess.source === "mdns.service")) {
    return guess.state === "suggested"
      ? "The device announced a Mac model over mDNS." + seen
      : "The device announced its system version over mDNS." + seen;
  }
  if (kind === "os" && answer.source === "observed") {
    if (guess.source === "snmp") return "The device named this system in its SNMP description." + seen;
    if (guess.source === "ubiquiti.discovery") return "The device reported this firmware through UniFi discovery." + seen;
    if (guess.source === "cast.info") return "The device reported this firmware through Cast." + seen;
    if (guess.source === "airplay.info") return "The device reported this firmware through AirPlay." + seen;
    if (guess.source === "hue.info") return "The Hue bridge reported this software version." + seen;
    if (guess.source === "hp.printer") return "The printer reported its firmware through IPP." + seen;
    if (guess.source === "smb") return "The device reported this operating system through SMB." + seen;
  }
  if (kind === "os" && guess.source === "ssh-banner") {
    return "The SSH server says it was packaged for " + (guess.target?.label ?? guess.label) + "." + seen;
  }
  if (kind === "os" && guess.source === "nmap-service") return "An Nmap service probe reported this operating system." + seen;
  if (kind === "os" && guess.source === "banner-grab") return "A service banner suggests this operating system." + seen;
  if (evidence?.source === "certificate" && answer.product_id === "talos-linux") {
    return "The TLS certificate on TCP port 50000 names both talos and talos.default." + seen;
  }
  if (evidence?.source === "host-os") return "Our best guess, from the network scan." + seen;
  if (evidence?.source === "dns.reverse") return "Our best guess, from the network name." + seen;
  if (!evidence.observed_at && answer.state !== "reported") return "Our best guess from the information available.";
  return "Our best guess, from what the device says about itself." + seen;
}

function AnswerRow({ kind, answer, identity, disabled, canDecide, canSetOS, start, save, undo, detailed = false }: {
  detailed?: boolean;
  kind: EditableKind;
  answer: Answer;
  identity: Identity;
  disabled: boolean;
  canDecide: boolean;
  canSetOS: boolean;
  start: (kind: EditableKind, answer: Answer, suggestion?: Target) => void;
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
    if (action === "select" && kind === "os") {
      start(kind, answer, target);
    } else void save(decisionFor(identity, { kind, scope, action, ...targetFields(target) }));
  };
  if (detailed) return (
    <AnswerSummary answer={answer} device={kind === "hardware"} detailed
      undo={canDecide ? undoButton : undefined}
      suggestionActions={canDecide ? (item) => (
        <div className="flex flex-wrap gap-1">
          <Button variant="secondary" disabled={disabled} aria-label={`Accept ${item.label} · ${context}`}
            onClick={() => choose("select", item)}>Accept</Button>
          <Button variant="ghost" disabled={disabled} aria-label={`Reject ${item.label} · ${context}`}
            onClick={() => choose("reject", item)}>Reject</Button>
        </div>
      ) : undefined}
    />
  );

  const guess = answer.shown;
  const target = guess?.target;
  const confirmOS = kind === "os" && canSetOS && os.source === "observed" && (os.family || os.product_id) && guess?.state === "accepted";
  const selectable = target && (target.product_id || target.label);
  const chosen = guess?.state === "accepted" && answer.source === "operator";
  return (
    <>
      <p>{explanation(answer, guess, kind)}</p>
      {answer.state === "accepted" && answer.support === "ended" && <p className="text-warning">Support ended</p>}
      {canDecide && (
        <div className="flex flex-wrap items-center gap-1 [&>button]:px-2">
          {confirmOS ? (
            <Button disabled={disabled} onClick={() => void save({
              confirm: true, family: os.family ?? undefined, name: os.label ?? undefined, version: os.version ?? undefined,
            })}>Correct</Button>
          ) : selectable && !chosen && (
            <Button disabled={disabled} onClick={() => choose("select", target)}>Correct</Button>
          )}
          {selectable && (
            <Button variant="secondary" disabled={disabled} onClick={() => choose("reject", target)}>Wrong</Button>
          )}
          <Button variant="secondary" disabled={disabled} onClick={() => start(kind, answer)}>Choose another</Button>
          {answer.state !== "disputed" && answer.decision_ids.length > 0 && (
            <Button variant="ghost" disabled={disabled} aria-label={`Undo ${answerLabel(answer)} · ${context}`} onClick={() =>
              void save({ action: "revoke", supersedes: answer.decision_ids })}>Undo</Button>
          )}
          {kind === "hardware" && answer.state !== "unknown" && (
            <Button variant="ghost" disabled={disabled}
              onClick={() => void save(decisionFor(identity, { kind, scope, action: "unknown" }))}>
              Unknown
            </Button>
          )}
          {kind === "os" && canSetOS && os.source === "operator" && (
            <Button variant="ghost" disabled={disabled} onClick={() => void save("automatic")}>Automatic</Button>
          )}
        </div>
      )}
    </>
  );
}
