import { LogViewer } from "../components/log-viewer";
import { useCan } from "../lib/permissions";
import { APIKeysCard } from "./admin/api-keys-card";
import { authGeneration, useAuth } from "../lib/auth";
import { AdminSection } from "./admin/admin-section";
import { SessionsCard } from "./admin/sessions-card";
import { SignInSettings } from "./admin/sign-in-settings";
import { SNMPCredentialWarnings } from "./admin/snmp-credentials";
import { SystemStatusCard } from "./admin/system-status-card";
import { WebhooksCard } from "./admin/webhooks-card";
import { WorkersCard } from "./admin/workers-card";

// One page per section of Admin; lib/admin-sections.ts lists them for the menu.

export function AdminStatusPage() {
  const canReadSNMP = useCan("GET", "/admin/snmp/credentials");
  return (
    <AdminSection id="status">
      <SystemStatusCard />
      {canReadSNMP && <SNMPCredentialWarnings />}
      <WorkersCard />
    </AdminSection>
  );
}

export function AdminSessionsPage() {
  return (
    <AdminSection id="sessions">
      <SessionsCard />
    </AdminSection>
  );
}

export function AdminSignInPage() {
  return (
    <AdminSection id="sign-in">
      <SignInSettings />
    </AdminSection>
  );
}

export function AdminAPIKeysPage() {
  const { signedIn, signingOut, authRequired } = useAuth();
  return (
    <AdminSection id="api-keys">
      {!authRequired && (
        <APIKeysCard key={authGeneration()} canWrite={signedIn && !signingOut} signingOut={Boolean(signingOut)} />
      )}
    </AdminSection>
  );
}

export function AdminWebhooksPage() {
  return (
    <AdminSection id="webhooks">
      <WebhooksCard />
    </AdminSection>
  );
}

export function AdminLogsPage() {
  return (
    <AdminSection id="logs" fill>
      <LogViewer />
    </AdminSection>
  );
}
