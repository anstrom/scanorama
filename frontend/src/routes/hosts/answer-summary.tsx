import type { ReactNode } from "react";
import { answerLabel, catalogNote, releaseLabel, type Answer, type Target } from "./identity";

const support = {
  supported: "Supported", ended: "Support ended", unknown: "Support unknown",
  "needs-review": "Support needs review", "not-assessed": null,
};

function CatalogNote({ target }: { target: Target }) {
  const note = catalogNote(target);
  return note && <span className="text-text-muted"> · {note}</span>;
}

type Evidence = NonNullable<Answer["evidence"]>;

function EvidenceLabel({ evidence, detailed }: { evidence: Evidence; detailed: boolean }) {
  const source = evidence.source === "banner-grab" ? "Service banner"
    : evidence.source === "nmap-script" ? "Nmap script banner" : evidence.source;
  return (
    <span className={evidence.state === "stale" ? "text-warning" : "text-text-muted"}>
      {evidence.state === "stale" && "Stale evidence · "}
      {source}
      {detailed && <> · <time dateTime={evidence.observed_at}>{new Date(evidence.observed_at).toLocaleString()}</time></>}
    </span>
  );
}

export function AnswerSummary({ answer, detailed = false, countedFamily, actions, suggestionActions, undo }: {
  answer: Answer;
  detailed?: boolean;
  countedFamily?: string;
  actions?: ReactNode;
  suggestionActions?: (item: Answer["suggestions"][number]) => ReactNode;
  undo?: (id: string, description: string) => ReactNode;
}) {
  const label = answerLabel(answer);
  return (
    <div className="space-y-1 wrap-anywhere">
      {label && (
        <div>
          <span className={answer.state === "disputed" ? "text-warning" : undefined}>{label}</span>
          <CatalogNote target={answer} />
          {"version" in answer && releaseLabel(answer) && <> · {releaseLabel(answer)}</>}
          {"family" in answer && answer.family && answer.family !== countedFamily && answer.label && <> · {answer.family} family</>}
          {answer.state === "accepted" && (
            <div className="text-[11px] text-text-muted">
              Accepted{answer.source !== answer.evidence?.source && ` · ${answer.source}`}
              {support[answer.support] && <> · <span className={answer.support === "ended" ? "text-danger" : undefined}>
                {support[answer.support]}
              </span></>}
            </div>
          )}
          {answer.evidence && <div className="text-[11px]">
            <EvidenceLabel evidence={answer.evidence} detailed={detailed} />
          </div>}
        </div>
      )}
      {answer.choices.map((choice) => (
        <div key={choice.decision_id}>
          Choice · {[choice.label ?? choice.family ?? choice.state, choice.label && choice.family, releaseLabel(choice), catalogNote(choice)].filter(Boolean).join(" · ")}
          {undo?.(choice.decision_id, choice.label ?? choice.family ?? choice.state)}
        </div>
      ))}
      {actions}
      {answer.suggestion_state === "conflicting" && answer.state !== "unidentified" && (
        <div className="text-warning">Conflicting evidence</div>
      )}
      {answer.suggestions.map((item, index) => (
        <div key={index} className="text-text-secondary">
          <span className="italic">Suggestion · </span>{item.label}<CatalogNote target={item} />
          <div className="text-[11px]"><EvidenceLabel evidence={item.evidence} detailed={detailed} /></div>
          {suggestionActions?.(item)}
        </div>
      ))}
      {answer.rejected.map((item) => (
        <div key={item.decision_id} className="text-text-muted">
          Rejected · {item.label}<CatalogNote target={item} />{undo?.(item.decision_id, `rejection of ${item.label}`)}
        </div>
      ))}
    </div>
  );
}
