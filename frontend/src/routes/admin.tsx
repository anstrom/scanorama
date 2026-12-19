import { FileText } from "lucide-react";
import { LogViewer } from "../components/log-viewer";
import { useAuth } from "../lib/auth";
import { useCan } from "../lib/permissions";
import { SessionsCard } from "./admin/sessions-card";
import { SettingsCard } from "./admin/settings-card";
import { SystemStatusCard } from "./admin/system-status-card";
import { WebhooksCard } from "./admin/webhooks-card";
import { WorkersCard } from "./admin/workers-card";

// ── Page ───────────────────────────────────────────────────────────────────────

export function AdminPage() {
  const { signedIn } = useAuth();
  // Logs, webhooks and sessions are admin-only, reads included. Sessions
  // exist only when the server requires sign-in.
  const canReadLogs = useCan("GET", "/admin/logs");
  const canReadWebhooks = useCan("GET", "/webhooks");
  const canManageSessions = useCan("GET", "/auth/sessions") && signedIn;

  return (
    <div className="space-y-4 max-w-5xl">
      {/* Page header */}
      <div className="mb-2">
        <h1 className="text-sm font-semibold text-text-primary">Admin</h1>
        <p className="text-xs text-text-muted mt-0.5">
          System health, worker pool status, and server configuration.
        </p>
      </div>

      {/* Section 1 — System Status */}
      <SystemStatusCard />

      {/* Section 2 — Workers */}
      <WorkersCard />

      {/* Section 3 — Configuration */}
      <SettingsCard />

      {/* Section 4 — Sessions */}
      {canManageSessions && <SessionsCard />}

      {/* Section 5 — Log Viewer */}
      {canReadLogs && (
        <div className="bg-surface rounded-lg border border-border overflow-hidden">
          <div className="px-4 py-3 border-b border-border flex items-center gap-2">
            <FileText className="h-4 w-4 text-text-muted" />
            <span className="text-xs font-medium text-text-primary">
              Log Viewer
            </span>
          </div>
          <div className="p-4">
            <LogViewer />
          </div>
        </div>
      )}

      {/* Section 6 — Webhooks */}
      {canReadWebhooks && <WebhooksCard />}
    </div>
  );
}
