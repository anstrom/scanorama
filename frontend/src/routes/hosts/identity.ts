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
    case "reported":
    case "described": return answer.label;
    case "disputed": return "Conflict";
    case "unknown": return "Unknown";
    case "none": return "None";
    case "unidentified": return answer.suggestion_state === "conflicting" ? "Conflicting evidence" : "Unidentified";
    case "suggested": return null;
  }
}
