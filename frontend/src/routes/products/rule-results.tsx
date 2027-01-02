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
  return rule.model_table ? (
    <details>
      <summary className="cursor-pointer text-accent">
        {rule.model_table.rows.length === 1 ? "1 code" : `${rule.model_table.rows.length} codes`} as text
      </summary>
      <pre className="mt-1 whitespace-pre-wrap rounded bg-surface-raised p-2">{ruleText(rule)}</pre>
    </details>
  ) : (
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

function AffectedHosts({ hosts, total }: { hosts: Proposal["hosts"]; total: number }) {
  if (!hosts.length) return null;
  const labels = (values: string[]) => values.join(", ") || <span className="text-text-muted">Nothing</span>;
  return (
    <div className="space-y-1">
      <h3 className="font-medium">What these hosts show</h3>
      <div role="region" aria-label="What these hosts show" tabIndex={0}
        className="relative max-h-60 overflow-auto rounded border border-border">
        <table className="w-full text-left">
          <thead className="sticky top-0 bg-surface-raised">
            <tr>{["Host", "Now", "After saving"].map((name) => (
              <th key={name} className="px-2 py-1 font-medium">{name}</th>
            ))}</tr>
          </thead>
          <tbody>
            {hosts.map((host) => (
              <tr key={host.host_id} className="border-t border-border/50 align-top">
                <td className="px-2 py-1">
                  {host.display_name || host.ip_address}
                  {!!host.display_name && host.display_name !== host.ip_address && (
                    <span className="block text-text-muted">{host.ip_address}</span>
                  )}
                </td>
                <td className="px-2 py-1">{labels(host.before)}</td>
                <td className="px-2 py-1">{labels(host.after)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {total > hosts.length && <p>The first {hosts.length} of {total} affected hosts are listed.</p>}
    </div>
  );
}

function ChangedRule({ change }: { change: Proposal["changes"][number] }) {
  return (["before", "after"] as const).map((side) => {
    const rule = change[side];
    return (
      <div key={side}>
        <p className="mb-1">{side === "before" ? "Before" : "After"} · {!rule ? "Absent" : rule.disabled ? "Disabled" : "Enabled"}</p>
        {rule && <RuleText rule={rule} />}
      </div>
    );
  });
}

export function RuleResults({ proposal }: { proposal: Proposal }) {
  const { changes, diagnostics, impact, target } = proposal;
  return (
    <div className="space-y-3">
      <div className="space-y-1 rounded border border-accent/30 bg-accent/5 p-3">
        <h3 className="font-medium">{impact.affected} of {impact.evaluated} hosts affected</h3>
        {target && <p>Other hosts affected · {impact.unrelated_affected}</p>}
        {impact.user_decided_affected > 0 && (
          <p>Affected hosts with a user-set device type · {impact.user_decided_affected}</p>
        )}
        {impact.new_candidates > 0 && <p>Hosts with new candidates · {impact.new_candidates}</p>}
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
      <AffectedHosts hosts={proposal.hosts} total={impact.affected} />
      <Diagnostics items={diagnostics} />
      {!changes.length && <p>No rules would change.</p>}
      {changes.map((change, index) => (change.after ?? change.before)?.model_table ? (
        // People add a maker in a form, so the rule behind it is a detail.
        <details key={index}>
          <summary className="cursor-pointer text-accent">Local rule {change.id}</summary>
          <div className="mt-2"><ChangedRule change={change} /></div>
        </details>
      ) : (
        <div key={index} className="space-y-2">
          <h3 className="font-medium">{change.id}</h3>
          <ChangedRule change={change} />
        </div>
      ))}
    </div>
  );
}
