import { deviceTypeLabel } from "../../lib/device-types";
import type { components } from "../../api/types";
import type { HostResponse } from "./types";

export type Identity = components["schemas"]["identity.HostIdentity"];
export type Answer = Identity["hardware"] | Identity["os"] | Identity["software"][number];
export type Scope = Answer["scope"];
export type Target = Pick<Answer, "product_id" | "label">;

const unidentified: Identity["hardware"] = {
  state: "unidentified", source: null, product_id: null, label: null, evidence: null,
  support: "not-assessed", scope: { type: "host" }, suggestion_state: "empty",
  choices: [], decision_ids: [], suggestions: [], rejected: [],
};
const empty: Identity = {
  hardware: unidentified,
  os: { ...unidentified, family: null, version: null, stated: [] },
  software: [],
};

// The wire contract always includes identity. The generated type also covers
// partial hosts (e.g. opening a deep link before the detail request resolves).
export function hostIdentity(host: Pick<HostResponse, "identity">): Identity {
  return host.identity ?? empty;
}

export function catalogNote(target: Target) {
  return target.label && !target.product_id ? "Not in catalog" : null;
}

export function scopeLabel(scope: Scope) {
  return scope.type === "host" ? "Host" :
    [scope.address, `${scope.port}/${scope.transport}`, scope.virtual_host].filter(Boolean).join(" · ");
}

// Keep the server's endpoint order within each group.
export function softwareRows(identity: Identity) {
  return identity.software.toSorted((a, b) =>
    Number(b.state === "accepted") - Number(a.state === "accepted"));
}

export function releaseLabel(value: {
  version?: string | null; edition?: string | null; build?: string | null;
}) {
  return [value.version, value.edition, value.build && `build ${value.build}`].filter(Boolean).join(" · ");
}

export function answerLabel(answer: Answer) {
  switch (answer.state) {
    case "accepted": return answer.label ?? ("family" in answer ? answer.family : null) ?? "Accepted";
    case "reported": return answer.label;
    case "disputed": return "Conflict";
    case "unknown": return "Unknown";
    case "unidentified": return answer.description ?? (answer.suggestion_state === "conflicting" ? null : "Unidentified");
    case "suggested": return null;
  }
}

export function isClusterAddress(host: HostResponse) {
  return host.kubernetes_role === "cluster_address" || host.kubernetes_role === "service_address";
}

export function typeLabel(type: HostResponse["device_type"]) {
  return type && type !== "unknown" ? deviceTypeLabel(type) : "—";
}

type Guess = {
  label: string;
  from: "answer" | "choice" | "suggestion" | "description";
  target?: Target;
  evidence?: Answer["evidence"];
};

function named(target: Target & { family?: string | null; version?: string | null }) {
  return target.label?.trim() || (target.family ? [target.family, target.version].filter(Boolean).join(" ") : "");
}

// Keep the winning target with the text so Correct and Wrong always act on
// what was shown. The server ranks candidates even when signals disagree.
export function bestGuess(answer: Answer, type?: HostResponse["device_type"]): Guess | undefined {
  switch (answer.state) {
    case "accepted":
    case "reported": {
      const label = "family" in answer && answer.label && answer.version
        ? [answer.label, answer.version].join(" ") : named(answer);
      return label ? { label, from: "answer", target: answer, evidence: answer.evidence } : undefined;
    }
    case "disputed": {
      const choice = answer.choices.findLast(named);
      return choice && { label: named(choice), from: "choice", target: choice };
    }
    case "unknown":
      return undefined;
  }
  const first = answer.suggestions[0];
  if (first) return { label: first.label, from: "suggestion", target: first, evidence: first.evidence };
  // A hardware description is "maker · type", or just one of the two.
  const maker = answer.description?.split(" · ")[0].trim();
  if (maker && maker !== typeLabel(type)) return { label: maker, from: "description" };
}
