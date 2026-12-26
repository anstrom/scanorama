import type {
  DNSZone,
  DNSZoneProvider,
  DNSZoneRequest,
} from "../../api/hooks/use-dns-zones";
import { isAzureProvider } from "./dns-zone-format";
import { charCount } from "../../lib/utils";

// ── Options ───────────────────────────────────────────────────────────────────

export const PROVIDER_OPTIONS: { value: DNSZoneProvider; label: string }[] = [
  { value: "axfr", label: "AXFR / Zone Transfer" },
  { value: "azure_dns", label: "Azure DNS (Public)" },
  { value: "azure_private_dns", label: "Azure Private DNS" },
];

// hmac-sha256 first: it is the server's default.
export const TSIG_ALGORITHMS = [
  "hmac-sha256",
  "hmac-sha512",
  "hmac-sha384",
  "hmac-sha224",
  "hmac-sha1",
];

const DEFAULT_INTERVAL = 60;
const MIN_INTERVAL = 5;
export const MAX_INTERVAL = 7 * 24 * 60;
export const MAX_NAME_LENGTH = 255;
const MAX_PORT = 65535;

// ── Form state and validation ─────────────────────────────────────────────────

// The kind of secret a provider takes: both Azure providers take the service
// principal's client secret, AXFR a TSIG key. A stored secret is kept only
// for a provider of the same kind.
function secretKind(provider?: string): "azure" | "tsig" {
  return isAzureProvider(provider) ? "azure" : "tsig";
}

/** Whether a zone being edited keeps its stored secret under provider. */
export function hasKeepableSecret(zone: DNSZone | undefined, provider: string): boolean {
  return !!zone?.has_secret && secretKind(zone.provider) === secretKind(provider);
}

export interface DNSZoneFormState {
  name: string;
  zoneName: string;
  provider: DNSZoneProvider;
  networkId: string;
  interval: string;
  enabled: boolean;
  server: string;
  tsigName: string;
  tsigAlgorithm: string;
  tenantId: string;
  clientId: string;
  subscriptionId: string;
  resourceGroup: string;
  secret: string;
  clearSecret: boolean;
}

export function initialForm(zone?: DNSZone): DNSZoneFormState {
  const c = zone?.config ?? {};
  return {
    name: zone?.name ?? "",
    zoneName: zone?.zone_name ?? "",
    provider: zone?.provider ?? "axfr",
    networkId: zone?.network_id ?? "",
    interval: String(zone?.sync_interval_minutes ?? DEFAULT_INTERVAL),
    enabled: zone?.enabled ?? true,
    server: c.server ?? "",
    tsigName: c.tsig_name ?? "",
    tsigAlgorithm: c.tsig_algorithm || TSIG_ALGORITHMS[0],
    tenantId: c.tenant_id ?? "",
    clientId: c.client_id ?? "",
    subscriptionId: c.subscription_id ?? "",
    resourceGroup: c.resource_group ?? "",
    secret: "",
    clearSecret: false,
  };
}

const ZONE_NAME_RE = /^(?!-)[A-Za-z0-9_-]{1,63}(\.(?!-)[A-Za-z0-9_-]{1,63})*\.?$/;

/** A server as host, host:port, IPv6 or [IPv6]:port. */
function serverError(server: string): string | null {
  if (!server) return "Server is required for a zone transfer.";
  if (/\s/.test(server)) return "Server must not contain spaces.";
  const bracketed = /^\[([^\]]+)\](?::(\d+))?$/.exec(server);
  const hostPort = /^([^:]+):(\d+)$/.exec(server);
  const port = bracketed?.[2] ?? hostPort?.[2];
  if (port !== undefined) {
    const n = Number(port);
    if (!Number.isInteger(n) || n < 1 || n > MAX_PORT) {
      return `Server port must be between 1 and ${MAX_PORT}.`;
    }
  } else if (server.includes(":") && !/^[0-9A-Fa-f:.]+$/.test(server)) {
    return "Server must be host or host:port, e.g. ns1.home.lan:53.";
  }
  return null;
}

/**
 * Builds the request for a form, or returns what is wrong with it. On edit,
 * zone is the stored zone: its secret is kept unless replaced or cleared.
 */
export function buildDNSZoneRequest(
  form: DNSZoneFormState,
  zone?: DNSZone,
): { body: DNSZoneRequest } | { error: string } {
  const name = form.name.trim();
  const zoneName = form.zoneName.trim().toLowerCase();
  if (!name) return { error: "Display name is required." };
  if (charCount(name) > MAX_NAME_LENGTH) {
    return { error: `Display name must be at most ${MAX_NAME_LENGTH} characters.` };
  }
  if (!zoneName) return { error: "Zone name is required (e.g. home.lan)." };
  if (!ZONE_NAME_RE.test(zoneName)) {
    return { error: `Zone name "${zoneName}" is not a valid DNS name.` };
  }

  const interval = Number(form.interval.trim());
  if (
    form.interval.trim() === "" ||
    !Number.isInteger(interval) ||
    (interval !== 0 && (interval < MIN_INTERVAL || interval > MAX_INTERVAL))
  ) {
    return {
      error: `Sync interval must be 0 (manual only) or ${MIN_INTERVAL} to ${MAX_INTERVAL} minutes.`,
    };
  }

  const secret = form.secret.trim();
  const storedSecret = hasKeepableSecret(zone, form.provider) && !form.clearSecret;
  const body: DNSZoneRequest = {
    name,
    zone_name: zoneName,
    provider: form.provider,
    enabled: form.enabled,
    sync_interval_minutes: interval,
    ...(form.networkId ? { network_id: form.networkId } : {}),
  };

  if (isAzureProvider(form.provider)) {
    const config = {
      tenant_id: form.tenantId.trim(),
      client_id: form.clientId.trim(),
      subscription_id: form.subscriptionId.trim(),
      resource_group: form.resourceGroup.trim(),
    };
    if (!config.tenant_id) return { error: "Tenant ID is required." };
    if (!config.client_id) return { error: "Client ID is required." };
    if (!config.subscription_id) return { error: "Subscription ID is required." };
    if (!config.resource_group) return { error: "Resource group is required." };
    if (!secret && !storedSecret) return { error: "Client secret is required." };
    body.config = config;
    if (secret) body.secret = secret;
    // Replacing another provider's stored secret needs no clear: the new
    // one overwrites it.
    return { body };
  }

  const server = form.server.trim();
  const sErr = serverError(server);
  if (sErr) return { error: sErr };
  const tsigName = form.tsigName.trim();
  if (!tsigName) {
    if (secret) return { error: "A TSIG secret needs a TSIG key name." };
    body.config = { server };
    // Without a key name the zone takes no secret: drop a stored one.
    if (zone?.has_secret) body.clear_secret = true;
    return { body };
  }
  if (/\s/.test(tsigName)) return { error: "TSIG key name must not contain spaces." };
  if (form.clearSecret) {
    return {
      error:
        "A TSIG key name needs a secret: remove the key name to clear the stored secret, or enter a new one.",
    };
  }
  if (!secret && !storedSecret) {
    return { error: "TSIG secret is required with a TSIG key name." };
  }
  if (secret && !/^[A-Za-z0-9+/]+={0,2}$/.test(secret)) {
    return { error: "TSIG secret must be the base64 key." };
  }
  body.config = { server, tsig_name: tsigName, tsig_algorithm: form.tsigAlgorithm };
  if (secret) body.secret = secret;
  return { body };
}

