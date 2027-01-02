import { describe, it, expect, beforeEach } from "vitest";
import { act, renderHook } from "@testing-library/react";
import {
  isAdminOnlyPath,
  roleAllows,
  useCan,
  type Method,
} from "./permissions";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "./auth";

// Mirrors TestRoleAllows in internal/auth/authorize_test.go.
const cases: [string, string, Method, string, boolean][] = [
  ["reader reads hosts", "readonly", "GET", "/hosts", true],
  ["reader reads settings", "readonly", "GET", "/admin/settings", true],
  ["reader cannot start a scan", "readonly", "POST", "/scans/1/start", false],
  ["reader cannot delete a host", "readonly", "DELETE", "/hosts/1", false],
  ["reader cannot list sessions", "readonly", "GET", "/auth/sessions", false],
  ["operator creates a scan", "operator", "POST", "/scans", true],
  [
    "operator triggers smart scan",
    "operator",
    "POST",
    "/smart-scan/trigger-batch",
    true,
  ],
  ["operator edits a schedule", "operator", "PUT", "/schedules/1", true],
  ["operator starts discovery", "operator", "POST", "/discovery/1/start", true],
  [
    "operator discovers a network",
    "operator",
    "POST",
    "/networks/1/discover",
    true,
  ],
  ["operator scans a network", "operator", "POST", "/networks/1/scan", true],
  ["operator writes profiles", "operator", "POST", "/profiles", true],
  [
    "operator cannot delete profiles",
    "operator",
    "DELETE",
    "/profiles/x",
    false,
  ],
  ["operator cannot edit a network", "operator", "PUT", "/networks/1", false],
  ["reader reads dns zones", "readonly", "GET", "/dns-zones", true],
  [
    "reader reads dns zone records",
    "readonly",
    "GET",
    "/dns-zones/1/records",
    true,
  ],
  [
    "reader cannot sync a dns zone",
    "readonly",
    "POST",
    "/dns-zones/1/sync",
    false,
  ],
  ["operator syncs a dns zone", "operator", "POST", "/dns-zones/1/sync", true],
  ["operator cannot add a dns zone", "operator", "POST", "/dns-zones", false],
  ["operator cannot edit a dns zone", "operator", "PUT", "/dns-zones/1", false],
  [
    "operator cannot delete a dns zone",
    "operator",
    "DELETE",
    "/dns-zones/1",
    false,
  ],
  ["admin adds a dns zone", "admin", "POST", "/dns-zones", true],
  ["admin deletes a dns zone", "admin", "DELETE", "/dns-zones/1", true],
  ["operator cannot tag hosts", "operator", "POST", "/hosts/bulk/tags", false],
  [
    "operator cannot change settings",
    "operator",
    "PUT",
    "/admin/settings",
    false,
  ],
  ["operator cannot add webhooks", "operator", "POST", "/webhooks", false],
  [
    "operator cannot revoke sessions",
    "operator",
    "DELETE",
    "/auth/sessions/1",
    false,
  ],
  ["admin changes settings", "admin", "PUT", "/admin/settings", true],
  ["admin lists sessions", "admin", "GET", "/auth/sessions", true],
  ["admin deletes hosts", "admin", "DELETE", "/hosts", true],
  ["admin reads webhooks", "admin", "GET", "/webhooks", true],
  ["admin reads webhook logs", "admin", "GET", "/webhooks/1/logs", true],
  ["admin reads alerts", "admin", "GET", "/alerts", true],
  ["admin reads a host's alerts", "admin", "GET", "/hosts/1/alerts", true],
  ["admin reads logs", "admin", "GET", "/admin/logs", true],
  ["admin streams logs", "admin", "GET", "/ws/logs", true],
  [
    "admin reads SNMP credentials",
    "admin",
    "GET",
    "/admin/snmp/credentials",
    true,
  ],
  ["admin reads API keys", "admin", "GET", "/apikeys", true],
  ["operator reads settings", "operator", "GET", "/admin/settings", true],
  ["operator reads status", "operator", "GET", "/admin/status", true],
  [
    "operator cannot answer a host's product",
    "operator",
    "PUT",
    "/hosts/1/product",
    false,
  ],
  [
    "operator cannot clear a host's product",
    "operator",
    "DELETE",
    "/hosts/1/product",
    false,
  ],
  ["admin answers a host's product", "admin", "PUT", "/hosts/1/product", true],
  [
    "admin clears a host's product",
    "admin",
    "DELETE",
    "/hosts/1/product",
    true,
  ],
  ["operator reads a host", "operator", "GET", "/hosts/1", true],
  ["operator streams scans", "operator", "GET", "/ws/scans", true],
  ["unknown role reads nothing", "superuser", "GET", "/hosts", false],
  ["empty role", "", "GET", "/hosts", false],
];

describe("roleAllows", () => {
  it.each(cases)("%s", (_name, role, method, path, want) => {
    expect(roleAllows(role, method, path)).toBe(want);
  });

  it.each(["readonly", "operator", "admin"])("allows %s to preview, reserving saves for admin", (role) => {
    expect(roleAllows(role, "GET", "/local-rules")).toBe(true);
    expect(roleAllows(role, "POST", "/local-rules/preview")).toBe(true);
    expect(roleAllows(role, "POST", "/catalog/contributions/preview")).toBe(true);
    expect(roleAllows(role, "POST", "/local-rules/confirm")).toBe(role === "admin");
  });

  it("treats a host's alert rules as admin-only", () => {
    expect(isAdminOnlyPath("/hosts/1/alerts")).toBe(true);
    expect(isAdminOnlyPath("/hosts/1/scans")).toBe(false);
    expect(roleAllows("operator", "GET", "/hosts/1/alerts")).toBe(false);
  });

  it("does not match a prefix inside another segment", () => {
    expect(isAdminOnlyPath("/webhooksx")).toBe(false);
  });
});

describe("useCan", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it("allows everything when the server confirms authentication is off", () => {
    markSessionKnown();
    const { result } = renderHook(() => [
      useCan("DELETE", "/hosts/1"),
      useCan("GET", "/webhooks"),
    ]);
    expect(result.current).toEqual([true, true]);
  });

  it("holds permissions until the session check answers", () => {
    const { result } = renderHook(() => [
      useCan("GET", "/webhooks"),
      useCan("POST", "/scans"),
    ]);
    expect(result.current).toEqual([false, false]);
    act(() => markSessionKnown());
    expect(result.current).toEqual([true, true]);
  });

  it("applies the signed-in user's role", () => {
    markSignedIn({
      display_name: "Ada",
      auth_method: "oidc",
      role: "operator",
    });
    const { result } = renderHook(() => [
      useCan("POST", "/scans"),
      useCan("PUT", "/networks/1"),
      useCan("GET", "/auth/sessions"),
    ]);
    expect(result.current).toEqual([true, false, false]);
  });

  it("denies access to an API key session missing a role", () => {
    markSignedIn({ display_name: "ci", auth_method: "api_key" });
    const { result } = renderHook(() => useCan("GET", "/auth/sessions"));
    expect(result.current).toBe(false);
  });
});
