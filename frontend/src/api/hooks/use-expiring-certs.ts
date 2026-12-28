import { apiFetch as authedFetch } from "../client";
import { useQuery } from "@tanstack/react-query";
import { usePollInterval } from "../poll";

const BASE = import.meta.env.VITE_API_BASE_URL ?? "/api/v1";

async function apiFetch<T>(path: string): Promise<T> {
  const res = await authedFetch(`${BASE}${path}`);
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw Object.assign(new Error("API error"), { status: res.status, body });
  }
  return res.json() as Promise<T>;
}

export interface ExpiringCertificate {
  host_id: string;
  host_ip: string;
  /** The name the host goes by; its address, with source "ip", when it has none. */
  display_name?: string;
  display_name_source?: string;
  /** The stored hostname, which may not be the display name. */
  hostname: string;
  port: number;
  protocol: string;
  subject_cn: string;
  sans?: string[];
  not_after: string;
  days_left: number;
  scanned_at: string;
}

export interface ExpiringCertificatesResponse {
  certificates: ExpiringCertificate[];
  days: number;
}

export function useExpiringCerts(days = 30) {
  return useQuery({
    queryKey: ["certificates", "expiring", days],
    queryFn: () =>
      apiFetch<ExpiringCertificatesResponse>(
        `/certificates/expiring?days=${days}`,
      ),
    refetchInterval: usePollInterval(5 * 60_000), // refresh every 5 minutes
  });
}
