import { describe, it, expect, beforeEach } from "vitest";
import { createElement, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import {
  isAdminOnlyPath,
  roleAllows,
  ReadOnlyScope,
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
  ["operator reads a host", "operator", "GET", "/hosts/1", true],
  ["operator streams scans", "operator", "GET", "/ws/scans", true],
  ["unknown role reads nothing", "superuser", "GET", "/hosts", false],
  ["empty role", "", "GET", "/hosts", false],
];

describe("roleAllows", () => {
  it.each(cases)("%s", (_name, role, method, path, want) => {
    expect(roleAllows(role, method, path)).toBe(want);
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

  it("allows everything for a session without a role once known", () => {
    markSessionKnown();
    const { result } = renderHook(() => [
      useCan("DELETE", "/hosts/1"),
      useCan("GET", "/webhooks"),
    ]);
    expect(result.current).toEqual([true, true]);
  });

  it("holds admin-only paths until the session check answers", () => {
    const { result } = renderHook(() => [
      useCan("GET", "/webhooks"),
      useCan("POST", "/scans"),
    ]);
    expect(result.current).toEqual([false, true]);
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

  it("does not limit an API key session", () => {
    markSignedIn({ display_name: "ci", auth_method: "api_key" });
    const { result } = renderHook(() => useCan("GET", "/auth/sessions"));
    expect(result.current).toBe(true);
  });

  it.each([
    ["an admin", { display_name: "Ada", auth_method: "oidc" as const, role: "admin" as const }],
    ["an API key", { display_name: "ci", auth_method: "api_key" as const }],
  ])("allows only reads inside a read-only scope, even for %s", (_, user) => {
    markSessionKnown();
    markSignedIn(user);
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(ReadOnlyScope, { children });
    const { result } = renderHook(
      () => [
        useCan("GET", "/hosts/1"),
        useCan("PUT", "/hosts/1"),
        useCan("POST", "/scans"),
        useCan("DELETE", "/hosts/1"),
        useCan("PATCH", "/hosts/1/custom-name"),
      ],
      { wrapper },
    );
    expect(result.current).toEqual([true, false, false, false, false]);
  });

  it("preserves an outer read-only scope", () => {
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(ReadOnlyScope, {
        children: createElement(ReadOnlyScope, { readOnly: false, children }),
      });
    const { result } = renderHook(() => useCan("PUT", "/hosts/1"), { wrapper });
    expect(result.current).toBe(false);
  });

  it("leaves writes alone when the scope is off", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(ReadOnlyScope, { readOnly: false, children });
    const { result } = renderHook(() => useCan("PUT", "/hosts/1"), { wrapper });
    expect(result.current).toBe(true);
  });
});
