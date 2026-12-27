import type {
  CatalogProduct,
  CurrentIdentity,
  HostIdentities,
  IdentityDecision,
  IdentityRecord,
  IdentitySubject,
  LifecycleAssessment,
  LifecycleFinding,
} from "../../api/hooks/use-identities";

/** Reason codes from internal/lifecycle and internal/identity that need more words. */
const REASONS: Record<string, string> = {
  "unmapped-product": "No support schedule is mapped to this product",
  "missing-version": "The version is not known",
  "ambiguous-version": "The version does not match one release",
  "unknown-edition": "The edition's support terms are not known",
  "unverified-package-source": "The package source may follow another schedule",
  "missing-cycle": "The schedule does not list this release",
  "missing-status": "The schedule does not state support for this release",
  "conflicting-schedule": "The schedule contradicts itself",
  "invalid-snapshot": "No usable support schedule",
  "stale-snapshot": "The support schedule is out of date",
  "identity-conflict": "Reports disagree on the product",
  "version-conflict": "Reports disagree on the version",
  "edition-conflict": "Reports disagree on the edition",
  "build-conflict": "Reports disagree on the build",
  "package-source-conflict": "Reports disagree on the package source",
  "missing-evidence": "The product is no longer reported",
  "unknown-support": "Support can no longer be determined",
  "supported-release": "A supported release was seen",
  "schedule-corrected": "The support schedule was corrected",
  // An identity that is not accepted is not assessed, for its own state.
  candidate: "Not assessed until the product is accepted",
  disputed: "Not assessed until the dispute is settled",
  stale: "Not assessed, the evidence is too old",
};

const SOURCES: Record<string, string> = {
  "port-scan": "port scan",
  "host-os": "OS detection",
  "inventory-import": "inventory import",
  operator: "an operator",
};

export function describeSource(source: string): string {
  return SOURCES[source] ?? source;
}

const ACTOR_ID_LENGTH = 8;

/** The server records an operator as a hash; its start tells operators apart. */
export function describeActor(actor: string): string {
  const id = /^operator:([0-9a-f]+)$/.exec(actor)?.[1];
  return id ? `operator ${id.slice(0, ACTOR_ID_LENGTH)}` : actor;
}

export function describeReason(reason: string): string {
  return REASONS[reason] ?? describeCode(reason);
}

/** Turns a code such as "maintenance-support" into words; prose is kept. */
export function describeCode(code: string): string {
  const words = /^[a-z0-9]+([-_][a-z0-9]+)+$/.test(code)
    ? code.replace(/[-_]/g, " ")
    : code;
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/**
 * Formats a calendar date. Support ends at 00:00 UTC, so the date is shown as
 * written rather than shifted to the browser's zone. Undefined without a date;
 * Go sends an unset time as year 1.
 */
export function formatDay(date?: string): string | undefined {
  if (!date || date.startsWith("0001-")) return undefined;
  const day = new Date(`${date.slice(0, 10)}T00:00:00Z`);
  if (Number.isNaN(day.getTime())) return undefined;
  return day.toLocaleDateString(undefined, {
    timeZone: "UTC",
    year: "numeric",
    month: "short",
    day: "numeric",
  });
}

/** E.g. "443/tcp · git.example · 192.0.2.20", or "Host" without a port. */
export function endpointLabel(subject: IdentitySubject): string {
  if (!subject.port) return "Host";
  return [
    `${subject.port}/${subject.transport || "tcp"}`,
    subject.virtual_host,
    subject.address,
  ]
    .filter(Boolean)
    .join(" · ");
}

/** Mirrors subjectKey in internal/identity: a host is one subject at any address. */
function subjectKey(s: IdentitySubject): string {
  if (!s.port) return "host";
  return [
    s.address ?? "",
    s.transport ?? "",
    s.port,
    (s.virtual_host ?? "").replace(/\.$/, ""),
  ]
    .join("|")
    .toLowerCase();
}

/** Products without a component each fill a slot of their own. */
const slotOf = (c: { component?: string; product: string }) =>
  c.component || c.product;

export function productName(
  catalog: CatalogProduct[] | undefined,
  id: string,
): string {
  return catalog?.find((p) => p.id === id)?.name ?? id;
}

/**
 * The latest identity decision about a claim's product and subject, whichever
 * observation it was based on. Revoked ones count: the server refuses a
 * decision that does not supersede the latest one.
 */
export function latestDecision(
  current: CurrentIdentity,
  decisions: IdentityDecision[],
  history: IdentityRecord[],
): IdentityDecision | undefined {
  const subjects = new Map(
    history.map(({ observation }) => [
      observation.id,
      subjectKey(observation.subject),
    ]),
  );
  subjects.set(current.observation_id, subjectKey(current.subject));
  const superseded = new Set(decisions.map((d) => d.supersedes));
  return decisions.findLast(
    (d) =>
      d.field === "identity" &&
      d.product === current.product &&
      slotOf(d) === slotOf(current) &&
      !superseded.has(d.id) &&
      (current.decision_ids?.includes(d.id) ||
        subjects.get(d.basis_observation) === subjectKey(current.subject)),
  );
}

/** A new report can displace the row that carried an operator confirmation.
 * Keep that decision reachable while it still conflicts with a current row. */
export function conflictingConfirmations(data: HostIdentities) {
  const observations = new Map(
    data.history.map(({ observation }) => [observation.id, observation.subject]),
  );
  // After a host merge two independent decision histories can refer to the
  // same slot. The server accepts an undo only for its last decision.
  const seen = new Set<string>();
  return [...data.decisions].reverse().flatMap((decision) => {
    if (decision.field !== "identity" || !decision.component) return [];
    const subject = observations.get(decision.basis_observation);
    if (!subject) return [];
    const key = JSON.stringify([
      subjectKey(subject),
      decision.component,
      decision.product,
    ]);
    if (seen.has(key)) return [];
    seen.add(key);
    if (decision.verdict !== "confirmed") return [];
    const rows = data.current.filter(
      (c) =>
        c.component === decision.component &&
        subjectKey(c.subject) === subjectKey(subject),
    );
    if (
      rows.some((c) => c.product === decision.product) ||
      !rows.some((c) => c.state === "disputed")
    ) return [];
    return [{ decision, subject }];
  });
}

/**
 * The newest version in the history of a claim whose current version is
 * unknown: from an earlier report, or from one that was not verified.
 */
export function lastReportedVersion(
  current: CurrentIdentity,
  history: IdentityRecord[],
): { version: string; observedAt: string } | undefined {
  if (current.version) return undefined;
  const [last] = history
    .flatMap((record) => record.claims ?? [])
    .filter(
      (c) =>
        c.version &&
        c.product === current.product &&
        slotOf(c) === slotOf(current) &&
        subjectKey(c.subject) === subjectKey(current.subject),
    )
    .sort((a, b) => Date.parse(b.observed_at) - Date.parse(a.observed_at));
  return last && { version: last.version!, observedAt: last.observed_at };
}

export interface LifecycleView {
  tone: "danger" | "success" | "warning" | "muted";
  label: string;
  /** Milestone, release cycle and provider. */
  basis: string;
  reason?: string;
}

/**
 * Words a lifecycle assessment. A stale one shows only what was last known: it
 * no longer supports a conclusion either way.
 */
export function describeLifecycle(
  assessment: LifecycleAssessment | undefined,
): LifecycleView {
  const status = assessment?.status;
  const day = formatDay(assessment?.end_of_life);
  // The server names a provider even for products it has no schedule for.
  const basis = assessment?.milestone
    ? [
        describeCode(assessment.milestone),
        assessment.cycle && `release ${assessment.cycle}`,
        assessment.provider,
      ]
        .filter(Boolean)
        .join(" · ")
    : "";
  const reason = assessment?.reason && describeReason(assessment.reason);

  if (assessment?.stale && (day || (status && status !== "unknown"))) {
    const known = day
      ? `listed end date ${day}`
      : status === "ended"
        ? "last known as ended"
        : "last known as supported";
    return {
      tone: "warning",
      label: `Schedule out of date, ${known}`,
      basis,
      // The label already says so.
      reason: assessment.reason === "stale-snapshot" ? undefined : reason,
    };
  }
  if (status === "ended") {
    return {
      tone: "danger",
      label: day ? `Support ended ${day}` : "Support ended",
      basis,
      reason,
    };
  }
  if (status === "supported") {
    return {
      tone: "success",
      label: day ? `Supported until ${day}` : "Supported",
      basis,
      reason,
    };
  }
  return {
    tone: "muted",
    label: day ? `Lifecycle unknown, listed end date ${day}` : "Lifecycle unknown",
    basis,
    reason: reason || "Not assessed",
  };
}

const KIND_ORDER = ["hardware", "os", "software"];

/** Host-wide products first, hardware before software, then by port. */
export function splitIdentities(current: CurrentIdentity[]) {
  const sorted = [...current].sort(
    (a, b) =>
      (a.subject.port ?? 0) - (b.subject.port ?? 0) ||
      KIND_ORDER.indexOf(a.kind) - KIND_ORDER.indexOf(b.kind) ||
      a.product.localeCompare(b.product),
  );
  const dismissed = (c: CurrentIdentity) =>
    ["rejected", "closed", "retracted"].includes(c.state);
  return {
    shown: sorted.filter((c) => !dismissed(c)),
    dismissed: sorted.filter(dismissed),
  };
}

export function splitFindings(findings: LifecycleFinding[]) {
  const settled = (f: LifecycleFinding) =>
    f.state === "resolved" || f.state === "withdrawn";
  return {
    active: findings.filter((f) => !settled(f)),
    settled: findings.filter(settled),
  };
}
