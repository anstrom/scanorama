import { Copy, KeyRound, Link2, LogIn, Users, type LucideIcon } from "lucide-react";
import { useEffect, useRef, type ReactNode } from "react";
import type { HandlersSignInConnection, HandlersSignInRole, HandlersSingleSignOn } from "../../api/generated";
import { useSignInSettings, useTestSignInConnection } from "../../api/hooks/use-sign-in-settings";
import { Button } from "../../components/button";
import { Skeleton } from "../../components/skeleton";
import { useToast } from "../../components/toast-provider";
import { formatAbsoluteTime, formatApiError } from "../../lib/utils";

const SETUP_GUIDE = "https://github.com/anstrom/scanorama/blob/main/docs/CONFIGURATION.md#single-sign-on-with-microsoft-entra-id-oidc";

function SignInPanel({ title, icon: Icon, children }: { title: string; icon: LucideIcon; children: ReactNode }) {
  return (
    <section className="min-w-0 rounded-lg border border-border bg-surface">
      <h2 className="flex items-center gap-2 border-b border-border px-4 py-3 text-sm font-medium text-text-primary">
        <Icon aria-hidden="true" className="size-4 text-text-muted" />
        {title}
      </h2>
      {children}
    </section>
  );
}

function Setting({ label, children }: { label: string; children?: ReactNode }) {
  return (
    <div className="min-w-0 space-y-1">
      <dt className="text-xs text-text-muted">{label}</dt>
      <dd className="break-words text-text-primary">{children || "Not set"}</dd>
    </div>
  );
}

function ProviderSettings({ provider }: { provider: HandlersSingleSignOn }) {
  const { toast } = useToast();
  const { issuer, client_id, redirect_url, client_secret_set, enabled } = provider;

  async function copyRedirect(address: string) {
    try {
      await navigator.clipboard.writeText(address);
      toast.success("Redirect address copied.");
    } catch {
      toast.error("Could not copy the redirect address. Check clipboard access.");
    }
  }

  return (
    <SignInPanel title="Single sign-on" icon={LogIn}>
      <div className="space-y-4 p-4 text-sm">
        {!enabled && (
          <div className="space-y-1">
            <p className="font-medium text-text-primary">Off</p>
            <p className="text-text-secondary">Let people sign in with their organization's identity provider.</p>
            <a className="text-accent underline underline-offset-2" href={SETUP_GUIDE} target="_blank" rel="noreferrer">
              Single sign-on setup instructions
            </a>
          </div>
        )}
        {(enabled || issuer || client_id || redirect_url || client_secret_set) && (
          <dl className="grid gap-x-6 gap-y-4 sm:grid-cols-2">
            {enabled && <Setting label="State">On</Setting>}
            <Setting label="Client secret">{client_secret_set ? "Set" : "Not set"}</Setting>
            <Setting label="Provider address (issuer)">{issuer && <span className="break-all">{issuer}</span>}</Setting>
            <Setting label="Client ID">{client_id && <span className="break-all">{client_id}</span>}</Setting>
            <div className="sm:col-span-2">
              <Setting label="Redirect address">
                {redirect_url && (
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="min-w-0 break-all">{redirect_url}</span>
                    <Button type="button" variant="secondary" aria-label="Copy redirect address"
                      icon={<Copy aria-hidden="true" className="size-3" />} onClick={() => void copyRedirect(redirect_url)}>
                      Copy
                    </Button>
                  </div>
                )}
              </Setting>
            </div>
            <Setting label="Scopes">{provider.scopes?.join(", ")}</Setting>
            <Setting label="Button text">Sign in with {provider.button_label}</Setting>
          </dl>
        )}
      </div>
    </SignInPanel>
  );
}

function Connection({ connection }: { connection?: HandlersSignInConnection }) {
  const test = useTestSignInConnection();
  const request = useRef<AbortController | null>(null);
  useEffect(() => () => request.current?.abort(), []);

  function startTest() {
    request.current = new AbortController();
    test.mutate(request.current.signal);
  }

  const unreachable = connection?.state === "unreachable";
  return (
    <SignInPanel title="Connection" icon={Link2}>
      <div className="space-y-4 p-4 text-sm">
        <div className="space-y-1" role="status">
          <p className="font-medium text-text-primary">
            {unreachable ? "Provider not reachable" : connection?.state === "connected" ? "Provider answered" : "Not checked yet"}
          </p>
          {connection?.checked_at && (
            <p className="text-xs text-text-muted">
              Last checked <time dateTime={connection.checked_at}>{formatAbsoluteTime(connection.checked_at)}</time>
            </p>
          )}
          {unreachable && <p className="text-text-secondary">{connection.reason} You can still sign in with an API key.</p>}
          {connection?.state === "connected" && (
            <p className="text-text-secondary">
              {connection.full_check ? "The discovery document and signing keys were available." : "The discovery document was available."}
            </p>
          )}
        </div>
        <Button type="button" variant="secondary" loading={test.isPending} onClick={startTest}>
          {test.isPending ? "Testing connection…" : "Test connection"}
        </Button>
        {test.isError && <p role="alert" className="text-danger">{formatApiError(test.error)}</p>}
      </div>
    </SignInPanel>
  );
}

function RoleMapping({ roles, claim }: { roles: HandlersSignInRole[]; claim?: string }) {
  return (
    <SignInPanel title="Roles" icon={Users}>
      <p className="px-4 py-3 text-sm text-text-secondary">
        When single sign-on is on, the provider's <code className="break-all">{claim}</code> claim assigns these roles.
      </p>
      <ul className="divide-y divide-border border-t border-border">
        {roles.map((role) => (
          <li key={role.role} className="grid gap-3 p-4 text-sm sm:grid-cols-[minmax(0,1fr)_minmax(0,2fr)_minmax(0,1.5fr)]">
            <h3 className="font-medium text-text-primary">{role.label}</h3>
            <ul aria-label="What this role allows" className="space-y-1 text-text-secondary">
              {role.capabilities?.map((capability) => <li key={capability}>{capability}</li>)}
            </ul>
            <div className="min-w-0 space-y-1">
              <p className="text-xs text-text-muted">Provider claim values</p>
              {role.claim_values?.length ? (
                <ul className="space-y-1 text-text-primary">
                  {role.claim_values.map((value) => <li key={value}><code className="break-all text-xs">{value}</code></li>)}
                </ul>
              ) : <p className="text-text-secondary">None mapped</p>}
            </div>
          </li>
        ))}
      </ul>
    </SignInPanel>
  );
}

export function SignInSettings() {
  const { data, isLoading, isError, error } = useSignInSettings();
  if (isLoading) return <Skeleton className="h-32" />;
  if (isError || !data?.single_sign_on) {
    return <p role="alert" className="text-sm text-danger">Could not load sign-in settings{error ? `: ${formatApiError(error)}` : "."}</p>;
  }

  const provider = data.single_sign_on;
  const variables = data.environment_variables ?? [];
  return (
    <div className="space-y-4">
      <SignInPanel title="Sign-in requirement" icon={KeyRound}>
        <div className="space-y-2 p-4 text-sm text-text-secondary">
          {data.auth_required ? (
            <p>This server requires sign-in. Sign in with an API key{provider.enabled ? " or single sign-on" : ""}.</p>
          ) : (
            <p>This server does not require sign-in. To require an API key or use single sign-on, set <code>api.auth_enabled: true</code> and configure an API key.</p>
          )}
          <p>{variables.length
            ? "Settings come from the config file, environment variables, and defaults."
            : "Settings come from the config file and defaults."}</p>
          {variables.length > 0 && (
            <div>
              <p className="text-xs text-text-muted">Environment variables in use</p>
              <ul className="flex flex-wrap gap-x-3 gap-y-1">
                {variables.map((name) => <li key={name}><code className="break-all text-xs">{name}</code></li>)}
              </ul>
            </div>
          )}
        </div>
      </SignInPanel>
      <div className={provider.enabled ? "grid items-start gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]" : undefined}>
        <ProviderSettings provider={provider} />
        {provider.enabled && <Connection connection={data.connection} />}
      </div>
      <RoleMapping roles={data.roles ?? []} claim={provider.role_claim} />
    </div>
  );
}
