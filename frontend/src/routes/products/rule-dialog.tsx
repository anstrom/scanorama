import { useEffect, useRef, useState } from "react";
import { ApiError, isConflict } from "../../api/errors";
import {
  useConfirmRules, usePreviewRules,
  type LocalRule, type RuleList, type RuleRequest, type TimedProposal,
} from "../../api/hooks/use-local-rules";
import type { HandlersErrorResponse } from "../../api/generated";
import { Button } from "../../components";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { MakerFields, type Attempt } from "./maker-fields";
import { addMakerLabel, makerDraft, makerProblems, makerRuleId, makerTable, serverProblem } from "./maker-draft";
import { ruleError } from "./rule-errors";
import { RuleResults, RuleText } from "./rule-results";
import { parseRuleDraft, ruleText } from "./rule-draft";

export type Change = Pick<RuleRequest, "action" | "rule" | "rule_id"> & {
  /** Edit a maker and its models in a form instead of as text. */
  maker?: boolean;
};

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
        <span>Rule YAML or model table JSON</span>
        <textarea className={cn(controlStyles.field, "block h-60 w-full p-2 font-mono")}
          spellCheck={false} required value={rule.yaml ?? ""}
          placeholder={"product:\n  kind: hardware\n  id: local-lab-sensor\n  name: Lab sensor\n  vendor: Example Labs\nrules:\n  - {signal: http_title, operator: exact, pattern: Lab sensor}"}
          onChange={(e) => setRule({ ...rule, yaml: e.target.value })} />
      </label>
      <p>Start the ID with <code>local-</code>. Use the same ID in a new product, platform or generic entry.
        To add a rule to an existing product, use <code>target</code> with its product ID.
        For model codes, paste a JSON object with a <code>model_table</code> field.</p>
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

function previewMinutesLeft(deadline: number) {
  const remaining = deadline - performance.now();
  return remaining <= 0 ? 0 : Math.max(1, Math.round(remaining / 60_000));
}

function Review({ proposal, canSave, busy, confirm }: {
  proposal: TimedProposal;
  canSave: boolean;
  busy: boolean;
  confirm: () => void;
}) {
  const { deadline } = proposal;
  const [minutesLeft, setMinutesLeft] = useState(() => deadline === undefined ? undefined : previewMinutesLeft(deadline));
  useEffect(() => {
    if (deadline === undefined) return;
    let timer: ReturnType<typeof setTimeout>;
    function update(expires: number) {
      setMinutesLeft(previewMinutesLeft(expires));
      const remaining = expires - performance.now();
      if (remaining > 0) timer = setTimeout(() => update(expires), Math.min(1_000, remaining));
    }
    update(deadline);
    return () => clearTimeout(timer);
  }, [deadline]);

  return (
    <>
      <RuleResults proposal={proposal} />
      {minutesLeft === 0 ? (
        <p role="alert">This preview expired. Preview again to check the latest changes.</p>
      ) : canSave && proposal.changes.length > 0 && (
        <>
          {minutesLeft !== undefined && (
            <p>Preview expires in about {minutesLeft} {minutesLeft === 1 ? "minute" : "minutes"}.</p>
          )}
          <Button type="button" loading={busy} onClick={() => {
            if (deadline === undefined || performance.now() < deadline) confirm();
            else setMinutesLeft(0);
          }}>Confirm and save</Button>
        </>
      )}
    </>
  );
}

export function RuleDialog({ change, list, hostId, saveNotice, reload, onClose, returnFocusTo }: {
  change: Change;
  list: RuleList;
  hostId?: string;
  saveNotice?: string;
  reload: () => Promise<unknown>;
  onClose: (saved: boolean) => void;
  returnFocusTo: string;
}) {
  const { action, rule: original, rule_id } = change;
  const title = change.maker ? (original ? "Edit maker" : addMakerLabel(saveNotice))
    : original ? "Edit local rule" : titles[action];
  // A disabled rule stays disabled on the server. Upsert rejects a disabled flag.
  const [rule, setRule] = useState<LocalRule>({
    id: original?.id ?? "", yaml: original ? ruleText(original) : "", override: original?.override,
  });
  const [maker, setMaker] = useState(() => change.maker ? makerDraft(original?.model_table, list.products) : undefined);
  const [attempt, setAttempt] = useState<Attempt>();
  const [proposal, setProposal] = useState<TimedProposal>();
  const [failure, setFailure] = useState("");
  const [reloadFailed, setReloadFailed] = useState(false);
  const submitting = useRef(false);
  const [busy, setBusy] = useState(false);
  const preview = usePreviewRules();
  const save = useConfirmRules();
  const dismiss = useDialogDismiss(() => { if (!busy) onClose(false); }, { returnFocusTo });
  const heading = useRef<HTMLHeadingElement>(null);
  const duplicate = !original && action === "upsert" && list.rules.some((r) => r.id === rule.id);
  const latest = original && list.rules.find((r) => r.id === original.id);
  const stale = proposal && proposal.revision !== list.revision;

  async function reloadRules() {
    try {
      await reload();
      setReloadFailed(false);
    } catch {
      setReloadFailed(true);
    }
  }

  async function submit(step: "preview" | "confirm" | "reload") {
    if (submitting.current) return;
    submitting.current = true;
    setBusy(true);
    if (step !== "reload") setFailure("");
    try {
      if (step === "reload") {
        await reloadRules();
      } else if (step === "confirm" && proposal) {
        await save.mutateAsync(proposal.handle);
        onClose(true);
      } else {
        const request: RuleRequest = { revision: list.revision, action };
        if (hostId) request.target_host = hostId;
        if (maker) {
          const problem = makerProblems(maker, list.products, original?.id).at(0);
          if (problem) {
            setAttempt({ draft: maker, problem });
            return;
          }
          const taken = [...list.rules.map((r) => r.id), ...list.products.map((p) => p.product.id ?? "")];
          request.rule = {
            id: original?.id ?? makerRuleId(maker.maker, maker.family, taken),
            model_table: makerTable(maker, list.products),
          };
        } else if (action === "upsert") {
          try {
            request.rule = parseRuleDraft(rule);
          } catch {
            setFailure("Check the model table JSON and try again.");
            return;
          }
        }
        if (rule_id) request.rule_id = rule_id;
        setProposal(await preview.mutateAsync(request));
        setAttempt(undefined);
      }
    } catch (error) {
      setProposal(undefined);
      const rejected = error instanceof ApiError && (error.body as HandlersErrorResponse | null)?.rule_error;
      const problem = maker && rejected && serverProblem(rejected, maker);
      if (problem) setAttempt({ draft: maker, problem, fromServer: true });
      else setFailure(ruleError(error));
      if (isConflict(error)) await reloadRules();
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
        {reloadFailed && (
          <div>
            <p role="alert" className="text-danger">Could not reload rules. Try again.</p>
            <Button variant="secondary" loading={busy} onClick={() => void submit("reload")}>Retry reload</Button>
          </div>
        )}
        {failure && original && !reloadFailed && (
          <details>
            <summary className="cursor-pointer text-accent">Current saved rule</summary>
            {latest ? <RuleText rule={latest} /> : <p>This rule no longer exists. Saving will recreate it.</p>}
          </details>
        )}
        {stale && <p role="alert">The rules changed. Preview again.</p>}
        {proposal && !stale ? (
          <Review proposal={proposal} canSave={!saveNotice} busy={busy} confirm={() => void submit("confirm")} />
        ) : (
          <form autoComplete="off" noValidate={!!maker} onSubmit={(e) => {
            e.preventDefault();
            if (!reloadFailed) void submit("preview");
          }}>
            <fieldset disabled={busy} className="min-w-0 space-y-3">
              {maker ? (
                <MakerFields draft={maker} setDraft={setMaker} products={list.products} ownId={original?.id} attempt={attempt} />
              ) : action === "upsert" && (
                <RuleFields list={list} rule={rule} setRule={setRule} editing={!!original} />
              )}
              {duplicate && <p role="alert">This ID already exists. Choose another ID or edit the existing rule.</p>}
              {action === "rollback" && <p>This restores the previous set of local rules.</p>}
              {action === "disable-all" && <p>Administrator rules will stay active.</p>}
              <p>A preview checks all hosts without saving anything.</p>
              <Button type="submit" loading={busy} disabled={duplicate || reloadFailed}>Preview changes</Button>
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
