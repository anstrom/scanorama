import { useClientPagination } from "../../hooks/use-pagination";
import { useState } from "react";
import { ConfirmAction } from "../../components/confirm-action";
import { KeyRound, LogOut, UserX, Users } from "lucide-react";
import {
  useRevokeSession,
  useRevokeUserSessions,
  useSessions,
  type WebSession,
} from "../../api/hooks/use-sessions";
import { Button } from "../../components/button";
import { PaginationBar } from "../../components/pagination-bar";
import { Skeleton } from "../../components/skeleton";
import { useToast } from "../../components/toast-provider";
import {
  formatAbsoluteTime,
  formatApiError,
  formatRelativeTime,
} from "../../lib/utils";

// Live web UI sessions. Roles are fixed at sign-in, so revoking a user's
// sessions is how a demotion in the identity provider takes effect at once.

const ROLE_LABELS: Record<NonNullable<WebSession["role"]>, string> = {
  admin: "Admin",
  operator: "Operator",
  readonly: "Reader",
};

const COLUMNS = ["User", "Role", "Signed in", "Expires", ""];

function UserCell({ session }: { session: WebSession }) {
  const isOIDC = session.auth_method === "oidc";
  return (
    <div className="flex items-start gap-2 min-w-0">
      {isOIDC ? (
        <Users className="h-3.5 w-3.5 text-text-muted shrink-0 mt-0.5" />
      ) : (
        <KeyRound className="h-3.5 w-3.5 text-text-muted shrink-0 mt-0.5" />
      )}
      <div className="flex flex-col min-w-0">
        <span className="text-text-primary truncate">
          {session.display_name || "—"}
        </span>
        <span className="text-[10px] text-text-muted truncate">
          {isOIDC ? session.preferred_username || "Single sign-on" : "API key"}
        </span>
      </div>
    </div>
  );
}

function SessionRow({ session }: { session: WebSession }) {
  const { toast } = useToast();
  const revoke = useRevokeSession();
  const revokeUser = useRevokeUserSessions();
  const [action, setAction] = useState<"one" | "all" | null>(null);
  const who = session.display_name || "this user";

  async function handleRevoke() {
    try {
      await revoke.mutateAsync(session.id ?? "");
      toast.success("Session ended.");
    } catch (err) {
      toast.error(`Failed to end the session: ${formatApiError(err)}`);
    }
  }

  async function handleRevokeUser() {
    if (!session.oidc_subject) return;
    try {
      const n = await revokeUser.mutateAsync(session.oidc_subject);
      toast.success(`Ended ${n} session${n === 1 ? "" : "s"} of ${who}.`);
    } catch (err) {
      toast.error(`Failed to end the sessions: ${formatApiError(err)}`);
    }
  }

  return (
    <tr className="border-b border-border last:border-0 hover:bg-surface-raised/50 transition-colors">
      <td className="px-4 py-3 max-w-64">
        <UserCell session={session} />
      </td>
      <td className="px-4 py-3 text-text-secondary">
        {session.role ? ROLE_LABELS[session.role] : "—"}
      </td>
      <td
        className="px-4 py-3 text-text-muted whitespace-nowrap"
        title={session.created_at && formatAbsoluteTime(session.created_at)}
      >
        {session.created_at ? formatRelativeTime(session.created_at) : "—"}
      </td>
      <td className="px-4 py-3 text-text-muted whitespace-nowrap">
        {session.expires_at ? formatAbsoluteTime(session.expires_at) : "—"}
      </td>
      <td className="px-4 py-3">
        {action ? (
          <ConfirmAction
            question={action === "all" ? `End every session of ${who}?` : `End this session of ${who}?`}
            pending={revoke.isPending || revokeUser.isPending}
            onCancel={() => setAction(null)}
            onConfirm={async () => {
              if (action === "all") await handleRevokeUser();
              else await handleRevoke();
              setAction(null);
            }}
          />
        ) : (
          <div className="flex items-center justify-end gap-1.5">
            <Button
              variant="ghost"
              onClick={() => setAction("one")}
              icon={<LogOut className="h-3 w-3" />}
            >
              End
            </Button>
            {session.oidc_subject && (
              <Button
                variant="ghost"
                onClick={() => setAction("all")}
                icon={<UserX className="h-3 w-3" />}
                title="End every session of this user"
              >
                End all
              </Button>
            )}
          </div>
        )}
      </td>
    </tr>
  );
}

export function SessionsCard() {
  const { data: sessions, isLoading, isError, error } = useSessions();
  const { rows, pagination } = useClientPagination(sessions ?? []);

  return (
    <div className="bg-surface rounded-lg border border-border overflow-hidden">
      <div className="px-4 py-3 border-b border-border flex items-center gap-2">
        <Users className="h-4 w-4 text-text-muted" />
        <span className="text-xs font-medium text-text-primary">Sessions</span>
        {sessions && sessions.length > 0 && (
          <span className="ml-auto text-[10px] text-text-muted">
            {sessions.length} active
          </span>
        )}
      </div>

      {isError ? (
        <p className="px-4 py-6 text-xs text-danger">
          Could not load sessions: {formatApiError(error)}
        </p>
      ) : !isLoading && sessions?.length === 0 ? (
        <p className="px-4 py-6 text-xs text-text-muted">
          No one is signed in to the web UI.
        </p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="border-b border-border">
                {COLUMNS.map((col) => (
                  <th
                    key={col}
                    className="text-left px-4 py-2 text-[10px] uppercase tracking-wide text-text-muted font-medium"
                  >
                    {col}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {isLoading &&
                Array.from({ length: 2 }).map((_, i) => (
                  <tr key={i} className="border-b border-border last:border-0">
                    {COLUMNS.map((col) => (
                      <td key={col} className="px-4 py-3">
                        <Skeleton className="h-3 w-20" />
                      </td>
                    ))}
                  </tr>
                ))}
              {rows.map((s) => (
                <SessionRow key={s.id} session={s} />
              ))}
            </tbody>
          </table>
          {pagination && <PaginationBar {...pagination} />}
        </div>
      )}
    </div>
  );
}
