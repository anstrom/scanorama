import { useState, type ReactNode } from "react";
import { LeaveGuard } from "../../components/leave-guard";
import { ADMIN_SECTIONS, useAdminAccess, type AdminSectionId } from "../../lib/admin-sections";
import { useAuth } from "../../lib/auth";
import { useCan } from "../../lib/permissions";
import { cn } from "../../lib/utils";
import { SNMPCredentialNotice } from "./snmp-credentials";

/**
 * The frame of an Admin section: its content, or why this session can't open
 * it. The content is not mounted then, so it requests nothing.
 */
export function AdminSection({
  id,
  fill = false,
  children,
}: {
  id: AdminSectionId;
  /** Takes the whole width and height, for content that scrolls by itself. */
  fill?: boolean;
  children: ReactNode;
}) {
  const { authRequired } = useAuth();
  const current = useAdminAccess()[id];
  // Signing out clears the role. Behind the sign-in prompt, keep what was shown:
  // a section the last user couldn't open stays closed, an open one keeps its input.
  const [access, setAccess] = useState(current);
  if (!authRequired && access !== current) setAccess(current);
  const canReadSNMP = useCan("GET", "/admin/snmp/credentials");

  if (access !== "allowed") {
    const label = ADMIN_SECTIONS.find((s) => s.id === id)!.label;
    return (
      <p className="max-w-prose text-sm text-text-secondary">
        {access === "no-sign-in"
          ? "This server does not require sign-in, so there are no sessions to show."
          : `Only admins can open ${label}. Your role does not include it.`}
      </p>
    );
  }

  return (
    <div className={cn(fill ? "flex h-full min-h-80 flex-col gap-4" : "max-w-5xl space-y-4")}>
      {/* Status shows the full warning itself. */}
      {canReadSNMP && id !== "status" && <SNMPCredentialNotice />}
      {children}
      <LeaveGuard />
    </div>
  );
}
