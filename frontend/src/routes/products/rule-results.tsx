import type { LocalRule, Proposal, RuleList, RuleLookup } from "../../api/hooks/use-local-rules";
import type { ServicesLocalRuleOutcome, ServicesRuleProduct } from "../../api/generated";
import { AnswerSummary } from "../hosts/answer-summary";
import { scopeLabel, type Identity } from "../hosts/identity";
import { ruleText } from "./rule-draft";

export function Diagnostics({ items }: { items: RuleList["diagnostics"] }) {
  if (!items.length) return null;
  const warning = items.some((d) => d.recovery);
  return (
    <ul role={warning ? "alert" : undefined} className={warning
      ? "space-y-1 rounded border border-warning/30 bg-warning/10 p-2" : "text-text-secondary"}>
      {items.map((d, i) => (
        <li key={i}>
          <span className="capitalize">{d.source}</span> · <span>{d.message}</span>
          {d.recovery && <p className="font-medium">{d.recovery}</p>}
        </li>
      ))}
    </ul>
  );
}

export function RuleText({ rule }: { rule: LocalRule }) {
  return (
    <div className="space-y-1">
      {rule.override && (
        <p>Overrides {rule.override.target_id} · Version <code>{rule.override.target_version}</code></p>
      )}
      <pre className="whitespace-pre-wrap rounded bg-surface-raised p-2">{ruleText(rule)}</pre>
    </div>
  );
}

function Match({ match }: { match: RuleLookup["matches"][number] }) {
  const subject = match.subject;
  return (
    <li>
      {match.label} · {match.source} · {match.rule_id}
      {!!subject.port && <> · {subject.address}:{subject.port}/{subject.transport} {subject.virtual_host}</>}
      <ul className="ml-3 text-text-muted">
        {match.evidence.map((e, i) => (
          <li key={i}>
            {e.signal} · {e.reported_by}
            {e.supporting && " · supporting only"}{e.shared && " · shared"}
          </li>
        ))}
      </ul>
    </li>
  );
}

function HostAnswers({ identity, matches }: { identity: Identity; matches: RuleLookup["matches"] }) {
  return (
    <div className="space-y-2">
      <div>Hardware<AnswerSummary answer={identity.hardware} device /></div>
      <div>OS<AnswerSummary answer={identity.os} /></div>
      {identity.software.map((answer, i) => (
        <div key={i}>Software · {scopeLabel(answer.scope)}<AnswerSummary answer={answer} /></div>
      ))}
      <details>
        <summary className="cursor-pointer text-accent">All matches ({matches.length})</summary>
        <ul>{matches.map((m, i) => <Match key={i} match={m} />)}</ul>
      </details>
    </div>
  );
}

export function HostRules({ lookup }: { lookup: RuleLookup }) {
  return (
    <div className="space-y-1 rounded border border-border p-2">
      <h4 className="font-medium text-text-primary">Current results for this host</h4>
      {lookup.user_decided && <p>A user set this host’s device type.</p>}
      <HostAnswers identity={lookup.identity} matches={lookup.matches} />
      {!!lookup.candidates.length && (
        <>
          <p>Candidates with supporting or shared evidence only</p>
          <ul>{lookup.candidates.map((m, i) => <Match key={i} match={m} />)}</ul>
        </>
      )}
      {lookup.shared.map((s, i) => <p key={i}>Shared · {s.kind} · {s.name} · {s.source}</p>)}
      {lookup.platform_products.map((p, i) => (
        <p key={i}>Possible on {p.platform_id} · {p.product.name} {p.models?.join(", ")}</p>
      ))}
    </div>
  );
}

type Decision = ServicesLocalRuleOutcome;

function productLabel(p: ServicesRuleProduct) {
  return [p.label, p.id, p.source, p.model, ...(p.models ?? [])].filter(Boolean).join(" · ");
}

function HostResult({ decision }: { decision: Decision }) {
  return (
    <>
      <HostAnswers identity={decision.identity} matches={decision.matches} />
      {!!decision.models?.length && <p>Models · {decision.models.join(", ")}</p>}
      {decision.platforms.map((p) => <p key={p}>Platform · {p}</p>)}
      {decision.platform_products.map((p, i) => <p key={i}>Possible on {p.platform_id} · {productLabel(p)}</p>)}
      {decision.candidates.map((p, i) => <p key={i}>Candidate · {productLabel(p)}</p>)}
    </>
  );
}

export function RuleResults({ proposal }: { proposal: Proposal }) {
  const { changes, diagnostics, impact, target } = proposal;
  return (
    <div className="space-y-3">
      <div className="space-y-1 rounded border border-accent/30 bg-accent/5 p-3">
        <h3 className="font-medium">{impact.affected} of {impact.evaluated} hosts affected</h3>
        {target && <p>Other hosts affected · {impact.unrelated_affected}</p>}
        <p>Affected hosts with a user-set device type · {impact.user_decided_affected}</p>
        <p>Hosts with new candidates · {impact.new_candidates}</p>
        {target && (
          <div className="space-y-1 border-t border-border pt-2">
            <p className="font-medium">This host{target.user_decided && " · User-set device type"}</p>
            <p className="text-text-muted">Before</p>
            <HostResult decision={target.before} />
            <p className="text-text-muted">After</p>
            <HostResult decision={target.after} />
          </div>
        )}
      </div>
      <Diagnostics items={diagnostics} />
      {!changes.length && <p>No rules would change.</p>}
      {changes.map((change, index) => (
        <div key={index} className="space-y-2">
          <h3 className="font-medium">{change.id}</h3>
          {(["before", "after"] as const).map((side) => {
            const rule = change[side];
            return (
              <div key={side}>
                <p className="mb-1">{side === "before" ? "Before" : "After"} · {!rule ? "Absent" : rule.disabled ? "Disabled" : "Enabled"}</p>
                {rule && <RuleText rule={rule} />}
              </div>
            );
          })}
        </div>
      ))}
    </div>
  );
}
