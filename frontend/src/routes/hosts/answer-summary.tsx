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

const evidenceNames = new Map(Object.entries({
  "cast.info": "Cast device information", "airplay.info": "AirPlay device information",
  "hue.info": "Hue bridge information",
  catalog: "Hardware catalog", "hp.printer": "Printer firmware (IPP)",
  "host-os": "Nmap guess", smb: "SMB", certificate: "TLS certificate",
  "ssh-banner": "SSH greeting", "banner-grab": "Service banner", "nmap-script": "Nmap script banner", "nmap-service": "Nmap service probe",
  "dns.reverse": "Reverse DNS", "mdns.name": "mDNS name", "mdns.service": "mDNS service",
  "mdns.device": "mDNS model", "ubiquiti.discovery": "UniFi discovery", snmp: "SNMP",
  "roon.discovery": "Roon discovery",
}));

function EvidenceLabel({ evidence, detailed }: { evidence: Evidence; detailed: boolean }) {
  const adapter = evidence.adapter_observed_at;
  return (
    <span className={evidence.state === "stale" ? "text-warning" : "text-text-muted"}>
      {evidence.state === "stale" && "Stale evidence · "}
      {evidenceNames.get(evidence.source) ?? evidence.source}
      {evidence.open_port && ` + open port ${evidence.open_port}`}
      {detailed && <> · <time dateTime={evidence.observed_at}>{new Date(evidence.observed_at).toLocaleString()}</time></>}
      {evidence.appliance?.matched_mac ? " + matching MAC" : adapter && " + adapter vendor"}
      {adapter && detailed && <> · <time dateTime={adapter}>{new Date(adapter).toLocaleString()}</time></>}
    </span>
  );
}

export function AnswerSummary({ answer, device = false, detailed = false, countedFamily, suggestionActions, undo }: {
  answer: Answer;
  detailed?: boolean;
  device?: boolean;
  countedFamily?: string;
  suggestionActions?: (item: Answer["suggestions"][number]) => ReactNode;
  undo?: (id: string, description: string) => ReactNode;
}) {
  const label = answerLabel(answer);
  const inlineEvidence = device && !detailed && answer.state === "accepted";
  const showSource = answer.source && answer.source !== answer.evidence?.source &&
    !(device && answer.source === "observed");
  const primary = device ? "font-medium text-text-primary" : undefined;
  return (
    <div className="space-y-1 wrap-anywhere">
      {label && (
        <div>
          <span className={answer.state === "disputed" ? "text-warning" : primary}>{label}</span>
          {answer.state === "accepted" && !answer.evidence?.appliance && <CatalogNote target={answer} />}
          {answer.state === "reported" && <div className="text-[11px] text-text-muted">Reported by device</div>}
          {"version" in answer && releaseLabel(answer) && <> · {releaseLabel(answer)}</>}
          {"family" in answer && answer.family && answer.family !== countedFamily && answer.label && <> · {answer.family} family</>}
          {answer.state === "accepted" && (
            <div className="text-[11px] text-text-muted">
              Accepted{answer.evidence?.appliance?.model && " · Reported by device"}{showSource && ` · ${answer.source}`}
              {inlineEvidence && answer.evidence && <> · <EvidenceLabel evidence={answer.evidence} detailed={false} /></>}
              {support[answer.support] && <> · <span className={answer.support === "ended" ? "text-danger" : undefined}>
                {support[answer.support]}
              </span></>}
            </div>
          )}
          {answer.evidence && !inlineEvidence && <div className="text-[11px]">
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
      {answer.suggestion_state === "conflicting" && (
        <div className="text-warning">Conflicting evidence</div>
      )}
      {answer.suggestions.map((item, index) => (
        <div key={index} className="text-text-secondary">
          {!device && <span className="italic">Suggestion · </span>}
          <span className={label ? undefined : primary}>{item.label}</span><CatalogNote target={item} />
          <div className="text-[11px] text-text-muted">
            {device && "Suggestion · "}<EvidenceLabel evidence={item.evidence} detailed={detailed} />
          </div>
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
