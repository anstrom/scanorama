import type { CatalogProduct } from "../../api/hooks/use-catalog";
import type { DecisionRequest } from "../../api/hooks/use-host-decisions";
import type { Answer, Identity, Scope, Target } from "./identity";

export type Kind = keyof Pick<Identity, "hardware" | "os" | "software">;
export const kindName = { hardware: "hardware", os: "OS", software: "software" };

export function targetFields(target: Target) {
  if (target.product_id) return { product_id: target.product_id };
  return target.label ? { label: target.label } : {};
}

export function matchesName(product: CatalogProduct, name: string) {
  const key = name.trim().toLowerCase();
  return !!key && [product.name, ...(product.aliases ?? [])].some((s) => s.trim().toLowerCase() === key);
}

export function unlistedSoftware(rows: Identity["software"], scope: Scope) {
  return rows.filter((row) => sameScope(scope, row.scope) && !row.product_id && row.decision_ids.length > 0);
}

function sameTarget(target: Target, request: DecisionRequest) {
  return target.product_id ? target.product_id === request.product_id :
    !request.product_id && !!target.label && target.label.trim().toLowerCase() === request.label?.trim().toLowerCase();
}

function sameScope(a: Scope, b: Scope) {
  return a.type === b.type && a.address === b.address && a.transport === b.transport &&
    a.port === b.port && (a.virtual_host ?? "") === (b.virtual_host ?? "");
}

// Use the decisions the person actually saw. A rejection affects just one
// target. A hardware choice or OS pin also replaces all choices of that kind.
export function decisionFor(identity: Identity, input: Omit<DecisionRequest, "supersedes"> & {
  kind: Kind; scope: Scope;
}): DecisionRequest {
  const request = { ...input, supersedes: [] as string[] };
  const answers: Answer[] = input.kind === "software" ? identity.software : [identity[input.kind]];
  for (const answer of answers) {
    if (!sameScope(input.scope, answer.scope)) continue;
    if ((input.kind !== "software" && input.action !== "reject") || sameTarget(answer, request)) {
      request.supersedes.push(...answer.decision_ids);
    } else {
      for (const choice of answer.choices) {
        if (sameTarget(choice, request)) request.supersedes.push(choice.decision_id);
      }
    }
    for (const rejection of answer.rejected) {
      if (sameTarget(rejection, request)) request.supersedes.push(rejection.decision_id);
    }
  }
  return request;
}

export function requestKey(request: DecisionRequest) {
  return JSON.stringify([request.action, request.kind, request.scope, request.product_id, request.label]);
}
