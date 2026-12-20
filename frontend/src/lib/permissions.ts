import { createContext, createElement, useContext, type ReactNode } from "react";
import { useAuth, type SessionUser } from "./auth";

// What a web UI session with a role may do, mirroring the server's check
// (RoleAllows in internal/auth/authorize.go). The server enforces it; this
// copy only hides controls and pages that would answer 403. Keep the two in
// step: authorize.go's test table is mirrored in permissions.test.ts.

export type Role = NonNullable<SessionUser["role"]>;
export type Method = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

type Action = "read" | "write" | "delete";
type Resource =
  "scans" | "discovery" | "hosts" | "networks" | "profiles" | "admin";

// DefaultRoles in internal/auth/roles.go. Admin may do everything; readonly
// only reads, which every role may.
const OPERATOR: Record<Resource, readonly Action[]> = {
  scans: ["read", "write", "delete"],
  discovery: ["read", "write", "delete"],
  hosts: ["read"],
  networks: ["read"],
  profiles: ["read", "write"],
  admin: [],
};

// Paths only admin may use, reads included (adminOnlyPrefixes).
const ADMIN_ONLY_PREFIXES = [
  "auth/sessions",
  "webhooks",
  "alerts",
  "admin/logs",
  "admin/snmp",
  "ws/logs",
  "apikeys",
];

const trimSlashes = (path: string) => path.replace(/^\/+|\/+$/g, "");

/** Whether only admin may use path, reads included. */
export function isAdminOnlyPath(path: string): boolean {
  const p = trimSlashes(path);
  if (ADMIN_ONLY_PREFIXES.some((x) => p === x || p.startsWith(`${x}/`))) {
    return true;
  }
  // A host's alert rules carry the same channel URLs: hosts/{id}/alerts.
  const segments = p.split("/");
  return (
    segments.length === 3 && segments[0] === "hosts" && segments[2] === "alerts"
  );
}

function actionForMethod(method: Method): Action {
  if (method === "GET") return "read";
  if (method === "DELETE") return "delete";
  return "write";
}

function resourceForPath(path: string): Resource {
  const segments = trimSlashes(path).split("/");
  switch (segments[0]) {
    case "scans":
    case "smart-scan":
    case "schedules":
      return "scans";
    case "discovery":
      return "discovery";
    case "profiles":
      return "profiles";
    case "hosts":
    case "tags":
    case "devices":
    case "groups":
      return "hosts";
    case "exclusions":
      return "networks";
    case "networks":
      // Discovering or scanning a network is scan work, not a change to it.
      if (segments[2] === "discover") return "discovery";
      if (segments[2] === "scan") return "scans";
      return "networks";
    default:
      return "admin";
  }
}

/**
 * Whether a session with role may send a method request to path, the API
 * path below /api/v1 (e.g. "/scans/123/start"). An unknown role may do
 * nothing.
 */
export function roleAllows(
  role: string,
  method: Method,
  path: string,
): boolean {
  if (role !== "admin" && role !== "operator" && role !== "readonly") {
    return false;
  }
  if (isAdminOnlyPath(path)) return role === "admin";
  const action = actionForMethod(method);
  if (action === "read" || role === "admin") return true;
  if (role === "readonly") return false;
  return OPERATOR[resourceForPath(path)].includes(action);
}

const ReadOnlyScopeContext = createContext(false);

/**
 * Marks a subtree as read-only whatever the session's role: useCan inside it
 * answers false for every method but GET, so the controls it gates (edits,
 * scans, deletes, decisions) are not offered. Used for records that must not
 * change, such as a historical host.
 */
export function ReadOnlyScope({
  readOnly = true,
  children,
}: {
  readOnly?: boolean;
  children: ReactNode;
}) {
  const inherited = useContext(ReadOnlyScopeContext);
  return createElement(ReadOnlyScopeContext.Provider, { value: inherited || readOnly }, children);
}

/**
 * Whether this browser's session may send a method request to path. Sessions
 * without a role (API keys, or auth off) are not limited. Admin-only paths
 * also wait until the session check has answered, so a reader loading an
 * admin page directly does not fetch it before the role is known.
 */
export function useCan(method: Method, path: string): boolean {
  const readOnly = useContext(ReadOnlyScopeContext);
  const { user, sessionKnown } = useAuth();
  if (readOnly && method !== "GET") return false;
  if (isAdminOnlyPath(path) && !sessionKnown) return false;
  if (!user?.role) return true;
  return roleAllows(user.role, method, path);
}
