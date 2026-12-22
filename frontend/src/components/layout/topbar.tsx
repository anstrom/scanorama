import { cn } from "../../lib/utils";
import { Activity, Menu, UserRound } from "lucide-react";
import { useAuth, type SessionUser } from "../../lib/auth";
import { useHealth } from "../../api/hooks/use-system";
import { useWsStatus } from "../../lib/use-ws";
import type { WsStatus } from "../../lib/ws";
import { ThemeToggle } from "../theme-toggle";

interface TopbarProps {
  title: string;
  onOpenMenu?: () => void;
}

function wsDotClass(status: WsStatus): string {
  switch (status) {
    case "connected":
      return "bg-success";
    case "connecting":
      return "bg-warning animate-pulse";
    case "error":
      return "bg-danger";
    default:
      return "bg-text-muted";
  }
}

function wsLabel(status: WsStatus, signInRequired: boolean): string {
  // The socket stays closed while the sign-in prompt is open; that is not an
  // outage, so don't call it one.
  if (signInRequired && status === "disconnected") return "Sign-in required";
  switch (status) {
    case "connected":
      return "Live";
    case "connecting":
      return "Connecting…";
    case "error":
      return "WS Error";
    default:
      return "Offline";
  }
}

const ROLE_LABELS: Record<NonNullable<SessionUser["role"]>, string> = {
  admin: "Admin",
  operator: "Operator",
  readonly: "Reader",
};

/** The signed-in user and, for OIDC users, their role. */
function SignedInUser({ user }: { user: SessionUser }) {
  return (
    <div
      className="flex items-center gap-1.5 min-w-0"
      title={
        user.auth_method === "oidc" ? "Signed in" : "Signed in with an API key"
      }
    >
      <UserRound className="h-3.5 w-3.5 text-text-muted shrink-0" />
      <span className="text-text-secondary truncate max-w-48">
        {user.display_name}
      </span>
      {user.role && (
        <span className="px-1.5 py-0.5 rounded bg-surface-raised text-text-muted">
          {ROLE_LABELS[user.role]}
        </span>
      )}
    </div>
  );
}

export function Topbar({ title, onOpenMenu }: TopbarProps) {
  const { data: health } = useHealth();
  const isHealthy = health?.status === "healthy";
  const wsStatus = useWsStatus();
  const { signedIn, user, authRequired } = useAuth();

  return (
    <header className="flex items-center flex-wrap gap-2 min-h-12 shrink-0 px-3 py-1 md:px-4 border-b border-border bg-surface">
      {onOpenMenu && (
        <button
          aria-label="Open navigation"
          aria-haspopup="dialog"
          onClick={onOpenMenu}
          className="md:hidden p-2 text-text-secondary"
        >
          <Menu className="size-5" />
        </button>
      )}
      <h1 className="text-sm font-medium text-text-primary">{title}</h1>

      <div className="ml-auto flex min-w-0 flex-wrap items-center gap-3 text-xs">
        {signedIn && user?.display_name && (
          <>
            <SignedInUser user={user} />
            <span className="w-px h-3 bg-border" />
          </>
        )}

        {/* WebSocket status */}
        <div
          className="flex items-center gap-1.5"
          title={`WebSocket: ${wsStatus}`}
        >
          <span
            className={cn(
              "w-2 h-2 rounded-full shrink-0",
              wsDotClass(wsStatus),
            )}
          />
          <span
            className={cn(
              "text-text-muted",
              wsStatus === "connected" && "text-success",
              wsStatus === "error" && "text-danger",
            )}
          >
            {wsLabel(wsStatus, authRequired)}
          </span>
        </div>

        {/* Separator */}
        <span className="w-px h-3 bg-border" />

        {/* API health */}
        <div className="flex items-center gap-1.5">
          <Activity
            className={cn(
              "h-3.5 w-3.5",
              isHealthy ? "text-success" : "text-danger",
            )}
          />
          <span className="text-text-muted">
            {isHealthy ? "Healthy" : "Unhealthy"}
          </span>
        </div>

        {/* Separator */}
        <span className="w-px h-3 bg-border" />

        {/* Theme toggle */}
        <ThemeToggle />
      </div>
    </header>
  );
}
