import { useEffect, useRef, useState } from "react";
import { isConflict } from "../../api/errors";
import {
  useConfirmRules, usePreviewRules,
  type LocalRule, type Proposal, type RuleList, type RuleRequest,
} from "../../api/hooks/use-local-rules";
import { Button } from "../../components";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { ruleError } from "./rule-errors";
import { RuleResults, RuleText } from "./rule-results";

export type Change = Pick<RuleRequest, "action" | "rule" | "rule_id">;

const titles = {
  upsert: "New local rule",
  enable: "Enable rule",
  disable: "Disable rule",
  "disable-all": "Disable all local rules",
  rollback: "Roll back local rules",
};

function RuleFields({ rule, setRule, editing, list }: {
  rule: LocalRule;
  setRule: (rule: LocalRule) => void;
  editing: boolean;
  list: RuleList;
}) {
  const targets = list.products.filter((p) => p.source === "bundled" && p.version && p.product.id);
  const target = targets.find((p) => p.product.id === rule.override?.target_id);
  return (
    <>
      <label className="block space-y-1">
        <span>Rule ID</span>
        <input className={cn(controlStyles.field, "block w-full font-mono")} required
          readOnly={editing} value={rule.id} placeholder="local-lab-sensor"
          onChange={(e) => setRule({ ...rule, id: e.target.value })} />
      </label>
      <label className="block space-y-1">
        <span>Rule YAML</span>
        <textarea className={cn(controlStyles.field, "block h-60 w-full p-2 font-mono")}
          spellCheck={false} required value={rule.yaml}
          placeholder={"product:\n  kind: hardware\n  id: local-lab-sensor\n  name: Lab sensor\n  vendor: Example Labs\nrules:\n  - {signal: http_title, operator: exact, pattern: Lab sensor}"}
          onChange={(e) => setRule({ ...rule, yaml: e.target.value })} />
      </label>
      <p>Start the ID with <code>local-</code>. Use the same ID in a new product, platform or generic entry.
        To add a rule to an existing product, use <code>target</code> with its product ID.</p>
      <label className="block space-y-1">
        <span>Override bundled suggestions (optional)</span>
        <select className={cn(controlStyles.field, "block w-full")} value={rule.override?.target_id ?? ""}
          onChange={(e) => {
            const target_id = e.target.value;
            const target_version = targets.find((p) => p.product.id === target_id)?.version;
            setRule({ ...rule, override: target_version ? { target_id, target_version } : undefined });
          }}>
          <option value="">No override</option>
          {rule.override && !target && <option value={rule.override.target_id}>{rule.override.target_id} (missing)</option>}
          {targets.map(({ product }) => (
            <option key={product.id} value={product.id}>{product.name} · {product.id}</option>
          ))}
        </select>
      </label>
      {rule.override && (
        <p>Only a product entry can replace bundled suggestions. Saved decisions stay in place.</p>
      )}
      {rule.override && target?.version !== rule.override.target_version && (
        <p role="alert">The bundled product changed or is missing. Remove the override and select it again to use the current version.</p>
      )}
    </>
  );
}

function Review({ proposal, canSave, busy, confirm }: {
  proposal: Proposal;
  canSave: boolean;
  busy: boolean;
  confirm: () => void;
}) {
  const expires = Date.parse(proposal.expires_at);
  const [expired, setExpired] = useState(() => !(expires > Date.now()));
  useEffect(() => {
    const timer = setTimeout(() => setExpired(true), Math.max(0, expires - Date.now()));
    return () => clearTimeout(timer);
  }, [expires]);

  return (
    <>
      <RuleResults proposal={proposal} />
      {expired ? (
        <p role="alert">This preview expired. Preview again to check the latest changes.</p>
      ) : canSave && proposal.changes.length > 0 && (
        <>
          <p>Preview expires at <time dateTime={proposal.expires_at}>{new Date(expires).toLocaleTimeString()}</time>.</p>
          <Button type="button" loading={busy} onClick={() => {
            if (expires > Date.now()) confirm();
            else setExpired(true);
          }}>Confirm and save</Button>
        </>
      )}
    </>
  );
}

export function RuleDialog({ change, list, hostId, saveNotice, reload, onClose }: {
  change: Change;
  list: RuleList;
  hostId?: string;
  saveNotice?: string;
  reload: () => Promise<unknown>;
  onClose: (saved: boolean) => void;
}) {
  const { action, rule: original, rule_id } = change;
  const title = original ? "Edit local rule" : titles[action];
  // A disabled rule stays disabled on the server. Upsert rejects a disabled flag.
  const [rule, setRule] = useState<LocalRule>({
    id: original?.id ?? "", yaml: original?.yaml ?? "", override: original?.override,
  });
  const [proposal, setProposal] = useState<Proposal>();
  const [failure, setFailure] = useState("");
  const submitting = useRef(false);
  const [busy, setBusy] = useState(false);
  const preview = usePreviewRules();
  const save = useConfirmRules();
  const dismiss = useDialogDismiss(() => { if (!busy) onClose(false); });
  const heading = useRef<HTMLHeadingElement>(null);
  const duplicate = !original && action === "upsert" && list.rules.some((r) => r.id === rule.id);
  const latest = original && list.rules.find((r) => r.id === original.id);
  const stale = proposal && proposal.revision !== list.revision;

  async function submit(confirm: boolean) {
    if (submitting.current) return;
    submitting.current = true;
    setBusy(true);
    setFailure("");
    try {
      if (confirm && proposal) {
        await save.mutateAsync(proposal.handle);
        onClose(true);
      } else {
        const request: RuleRequest = { revision: list.revision, action };
        if (hostId) request.target_host = hostId;
        if (action === "upsert") request.rule = rule;
        if (rule_id) request.rule_id = rule_id;
        setProposal(await preview.mutateAsync(request));
      }
    } catch (error) {
      setProposal(undefined);
      setFailure(ruleError(error));
      if (isConflict(error)) await reload();
    } finally {
      submitting.current = false;
      setBusy(false);
      heading.current?.focus();
    }
  }

  return (
    <div {...dismiss} role="dialog" aria-label={title}
      className="fixed inset-0 z-[60] flex items-center justify-center bg-black/50 p-4 text-xs text-text-primary">
      <div className="max-h-full w-full max-w-2xl space-y-3 overflow-y-auto overscroll-contain rounded-lg border border-border bg-surface p-4 shadow-xl wrap-anywhere">
        <h2 ref={heading} tabIndex={-1} className="text-sm font-semibold">
          {title}{rule_id && ` · ${rule_id}`}{proposal && !stale && " · Preview"}
        </h2>
        {saveNotice && <p>{saveNotice}</p>}
        {failure && <p role="alert" className="text-danger">{failure}</p>}
        {failure && original && (
          <details>
            <summary className="cursor-pointer text-accent">Current saved rule</summary>
            {latest ? <RuleText rule={latest} /> : <p>This rule no longer exists. Saving will recreate it.</p>}
          </details>
        )}
        {stale && <p role="alert">The rules changed. Preview again.</p>}
        {proposal && !stale ? (
          <Review proposal={proposal} canSave={!saveNotice} busy={busy} confirm={() => void submit(true)} />
        ) : (
          <form autoComplete="off" onSubmit={(e) => { e.preventDefault(); void submit(false); }}>
            <fieldset disabled={busy} className="min-w-0 space-y-3">
              {action === "upsert" && (
                <RuleFields list={list} rule={rule} setRule={setRule} editing={!!original} />
              )}
              {duplicate && <p role="alert">This ID already exists. Choose another ID or edit the existing rule.</p>}
              {action === "rollback" && <p>This restores the previous set of local rules.</p>}
              {action === "disable-all" && <p>Administrator rules will stay active.</p>}
              <p>A preview checks all hosts without saving anything.</p>
              <Button type="submit" loading={busy} disabled={duplicate}>Preview changes</Button>
            </fieldset>
          </form>
        )}
        <div className="flex gap-2">
          {proposal && !stale && (
            <Button variant="secondary" disabled={busy} onClick={() => {
              setProposal(undefined);
              heading.current?.focus();
            }}>Back to changes</Button>
          )}
          <Button variant="ghost" disabled={busy} onClick={() => onClose(false)}>Cancel</Button>
        </div>
      </div>
    </div>
  );
}
