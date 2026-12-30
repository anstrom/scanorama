import { deviceTypeLabel } from "../../lib/device-types";
import type { components } from "../../api/types";
import type { HostResponse } from "./types";

export type Identity = components["schemas"]["identity.HostIdentity"];
export type Answer = Identity["hardware"] | Identity["os"] | Identity["software"][number];
export type Scope = Answer["scope"];
export type Target = Pick<Answer, "product_id" | "label">;

const unidentified: Identity["hardware"] = {
  state: "unidentified", shown: null, source: null, product_id: null, label: null, evidence: null,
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
    case "unidentified": return answer.description ?? (answer.suggestions.length || answer.suggestion_state === "conflicting" ? null : "Unidentified");
  }
}

export function deviceAddresses(rows: HostResponse[]) {
  return rows.flatMap((host) => {
    if (host.addresses?.length) return host.addresses;
    if (!host.id || !host.ip_address) return [];
    return [{ id: host.id, ip_address: host.ip_address, status: host.status ?? "unknown" }];
  });
}

export function joinable(host: HostResponse) {
  return !!host.id && !host.ip_vacated && !host.is_vip && !isClusterAddress(host) &&
    host.device_type !== "cluster_address" && host.device_type !== "service_address";
}

export function isClusterAddress(host: HostResponse) {
  return host.kubernetes_role === "cluster_address" || host.kubernetes_role === "service_address";
}

export function typeLabel(type: HostResponse["device_type"]) {
  return type && type !== "unknown" ? deviceTypeLabel(type) : "—";
}
