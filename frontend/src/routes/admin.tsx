import { FileText } from "lucide-react";
import { useSNMPCredentialWarnings } from "../api/hooks/use-system";
import { LogViewer } from "../components/log-viewer";
import { useAuth } from "../lib/auth";
import { useCan } from "../lib/permissions";
import { SessionsCard } from "./admin/sessions-card";
import { SettingsCard } from "./admin/settings-card";
import { SystemStatusCard } from "./admin/system-status-card";
import { WebhooksCard } from "./admin/webhooks-card";
import { WorkersCard } from "./admin/workers-card";

function SNMPCredentialWarnings() {
  const { data, isError } = useSNMPCredentialWarnings();
  if (!data?.length && !isError) return null;

  return (
    <section role="alert" className="rounded-lg border border-danger/30 bg-danger/10 p-4 text-xs">
      <h2 className="font-semibold text-danger">SNMP credentials</h2>
      {isError && <p>Could not check stored SNMP credentials.</p>}
      {data?.map((c) => (
        <p key={c.id} className="mt-1 break-words">
          {c.network_id ?? "Global"} ({c.version}) — {c.credential_error}
        </p>
      ))}
      {!!data?.length && (
        <p className="mt-2">
          If credentials remain unreadable after configuring the key, replace them with{" "}
          <code>PUT /api/v1/admin/snmp/credentials</code> using the same network and version.
        </p>
      )}
    </section>
  );
}

// ── Page ───────────────────────────────────────────────────────────────────────

export function AdminPage() {
  const { signedIn } = useAuth();
  // Logs, webhooks and sessions are admin-only, reads included. Sessions
  // exist only when the server requires sign-in.
  const canReadSNMP = useCan("GET", "/admin/snmp/credentials");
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
      {canReadSNMP && <SNMPCredentialWarnings />}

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
