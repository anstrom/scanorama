import { FileText, KeyRound, Link2, LogIn, Shield, Users } from "lucide-react";
import { useAuth } from "./auth";
import { useCan } from "./permissions";

/** The sections of Admin, in menu order. */
export const ADMIN_SECTIONS = [
  { id: "status", label: "Status", path: "/admin", icon: Shield },
  { id: "sign-in", label: "Sign-in", path: "/admin/sign-in", icon: LogIn },
  { id: "sessions", label: "Sessions", path: "/admin/sessions", icon: Users },
  { id: "api-keys", label: "API keys", path: "/admin/api-keys", icon: KeyRound },
  { id: "webhooks", label: "Webhooks", path: "/admin/webhooks", icon: Link2 },
  { id: "logs", label: "Logs", path: "/admin/logs", icon: FileText },
] as const;

export type AdminSectionId = (typeof ADMIN_SECTIONS)[number]["id"];

/** Why a section can't be opened: the role, or a server without sign-in. */
export type AdminSectionAccess = "allowed" | "role" | "no-sign-in";

/** Whether this browser's session can open each section. */
export function useAdminAccess(): Record<AdminSectionId, AdminSectionAccess> {
  const { signedIn, authRequired } = useAuth();
  const byRole = (allowed: boolean) => (allowed ? "allowed" : "role");
  const sessions = byRole(useCan("GET", "/auth/sessions"));
  return {
    status: byRole(useCan("GET", "/admin/status")),
    "sign-in": byRole(useCan("GET", "/admin/sign-in")),
    // Sessions exist only when the server requires sign-in. While the sign-in
    // prompt is open nobody is signed in, but the server does require it.
    sessions: sessions === "allowed" && !signedIn && !authRequired ? "no-sign-in" : sessions,
    "api-keys": byRole(useCan("GET", "/apikeys")),
    webhooks: byRole(useCan("GET", "/webhooks")),
    logs: byRole(useCan("GET", "/admin/logs")),
  };
}
