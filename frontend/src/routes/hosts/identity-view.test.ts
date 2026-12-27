import { describe, expect, it } from "vitest";
import type {
  CurrentIdentity,
  IdentityDecision,
} from "../../api/hooks/use-identities";
import {
  describeLifecycle,
  describeReason,
  endpointLabel,
  formatDay,
  lastReportedVersion,
  latestDecision,
} from "./identity-view";

const host = { scope: "", host_id: "one" };
const route = {
  ...host,
  address: "192.0.2.20",
  transport: "tcp",
  port: 443,
  virtual_host: "git.example",
};
const current: CurrentIdentity = {
  id: "claim-2",
  observation_id: "obs-2",
  subject: route,
  observed_at: "2026-12-26T10:00:00Z",
  source: "scan",
  product: "gitlab",
  kind: "software",
  component: "application",
  state: "accepted",
};
const decision = (over: Partial<IdentityDecision>): IdentityDecision => ({
  id: "d1",
  basis_observation: "obs-1",
  product: "gitlab",
  component: "application",
  field: "identity",
  verdict: "confirmed",
  actor: "admin",
  decided_at: "2026-12-26T12:00:00Z",
  ...over,
});
const record = (id: string, subject: typeof route | typeof host, version?: string, at = "2026-12-25T10:00:00Z") => ({
  observation: { id, subject },
  claims: [{ ...current, id: `c-${id}`, observation_id: id, subject, version, observed_at: at }],
});

describe("latestDecision", () => {
  it("finds a revoked decision based on an earlier observation of the endpoint", () => {
    const revoked = decision({ id: "d2", verdict: "revoked", supersedes: "d1" });
    const history = [
      record("obs-1", { ...route, transport: "TCP", virtual_host: "GIT.example." }),
    ];
    expect(latestDecision(current, [decision({}), revoked], history)?.id).toBe("d2");
  });

  it("ignores other endpoints, products and fields", () => {
    const history = [record("obs-1", { ...route, port: 8443 }), record("obs-2", route)];
    const others = [
      decision({}),
      decision({ id: "d2", basis_observation: "obs-2", product: "nginx" }),
      decision({ id: "d3", basis_observation: "obs-2", field: "version" }),
    ];
    expect(latestDecision(current, others, history)).toBeUndefined();
  });

  it("keeps a host decision across addresses", () => {
    const onHost = { ...current, subject: host };
    const history = [record("obs-1", { ...route, port: 0 })];
    expect(latestDecision(onHost, [decision({})], history)?.id).toBe("d1");
  });
});

describe("lastReportedVersion", () => {
  const history = [
    record("a", route, "17.8.1", "2026-12-20T10:00:00Z"),
    record("b", route, "17.8.2", "2026-12-21T10:00:00Z"),
    record("c", { ...route, port: 8443 }, "18.0.0", "2026-12-22T10:00:00Z"),
  ];

  it("takes the newest version of the same endpoint", () => {
    expect(lastReportedVersion(current, history)?.version).toBe("17.8.2");
  });

  it("stays out of the way of a known version", () => {
    expect(lastReportedVersion({ ...current, version: "18" }, history)).toBeUndefined();
  });
});

describe("describeLifecycle", () => {
  const day = formatDay("2025-04-17")!;

  it.each([
    [{ status: "ended", end_of_life: "2025-04-17" }, "danger", `Support ended ${day}`],
    [{ status: "ended" }, "danger", "Support ended"],
    [{ status: "supported", end_of_life: "2025-04-17" }, "success", `Supported until ${day}`],
    [{ status: "supported" }, "success", "Supported"],
    [
      { status: "unknown", stale: true, end_of_life: "2025-04-17" },
      "warning",
      `Schedule out of date, listed end date ${day}`,
    ],
    [{ status: "ended", stale: true }, "warning", "Schedule out of date, last known as ended"],
    [
      { status: "unknown", end_of_life: "2025-04-17", reason: "conflicting-schedule" },
      "muted",
      `Lifecycle unknown, listed end date ${day}`,
    ],
  ] as const)("words %o", (assessment, tone, label) => {
    expect(describeLifecycle(assessment)).toMatchObject({ tone, label });
  });

  it("gives the reason rather than staleness for an unmapped product", () => {
    expect(
      describeLifecycle({
        status: "unknown",
        stale: true,
        reason: "unmapped-product",
        provider: "endoflife.date",
      }),
    ).toEqual({
      tone: "muted",
      label: "Lifecycle unknown",
      basis: "",
      reason: "No support schedule is mapped to this product",
    });
  });

  it("copes without an assessment", () => {
    expect(describeLifecycle(undefined).label).toBe("Lifecycle unknown");
  });
});

it("words codes and keeps prose", () => {
  expect(describeReason("some-new-code")).toBe("Some new code");
  expect(describeReason("Checked by hand, twice")).toBe("Checked by hand, twice");
});

it("treats Go's zero time and bad dates as no date", () => {
  expect(formatDay("0001-01-01T00:00:00Z")).toBeUndefined();
  expect(formatDay("soon")).toBeUndefined();
});

it("labels endpoints", () => {
  expect(endpointLabel(route)).toBe("443/tcp · git.example · 192.0.2.20");
  expect(endpointLabel(host)).toBe("Host");
});
