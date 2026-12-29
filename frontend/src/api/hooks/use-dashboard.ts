import { apiFetch as authedFetch } from "../client";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { usePollInterval } from "../poll";
import { IDENTITY_RANK_KEY } from "../../lib/identity-sources";

const BASE = import.meta.env.VITE_API_BASE_URL ?? "/api/v1";

async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await authedFetch(`${BASE}${path}`, init);
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    const { message } = body as { message?: string };
    throw Object.assign(new Error(message ?? "API error"), { status: res.status, body });
  }
  return res.json() as Promise<T>;
}

// ── Stats summary ─────────────────────────────────────────────────────────────

export interface OSFamilyCount {
  family: string;
  count: number;
}

export interface DeviceTypeCount {
  device_type: string;
  count: number;
}

export interface PortCount {
  port: number;
  count: number;
}

export interface KnowledgeScoreDistribution {
  '0_25': number;
  '25_50': number;
  '50_75': number;
  '75_100': number;
}

export interface StatsSummary {
  hosts_by_status: Record<string, number>;
  hosts_by_os_family: OSFamilyCount[];
  top_ports: PortCount[];
  stale_host_count: number;
  pending_mac_conflicts?: number;
  hosts_with_mac_conflicts?: number;
  avg_scan_duration_s: number;
  avg_knowledge_score: number;
  knowledge_score_distribution: KnowledgeScoreDistribution;
  /** Host counts per device type, largest first; unclassified hosts count as "unknown". */
  hosts_by_device_type: DeviceTypeCount[];
}

export function useStatsSummary() {
  return useQuery({
    queryKey: ["stats", "summary"],
    queryFn: () => apiFetch<StatsSummary>("/stats/summary"),
    refetchInterval: usePollInterval(60_000),
  });
}

// ── Settings ──────────────────────────────────────────────────────────────────

export interface AppSetting {
  key: string;
  value: string;
  type: string;
  description: string;
  updated_at: string;
}

export function useSettings() {
  return useQuery({
    queryKey: ["admin", "settings"],
    queryFn: () =>
      apiFetch<{ settings: AppSetting[] }>("/admin/settings").then(
        (d) => d.settings,
      ),
    refetchInterval: false,
  });
}

export function useUpdateSetting() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ key, value }: { key: string; value: string }) =>
      apiFetch<{ key: string; updated: boolean }>("/admin/settings", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ key, value }),
      }),
    onSuccess: (_data, { key }) => {
      // Host names are part of most responses, so none of them may stay cached.
      void queryClient.invalidateQueries(
        key === IDENTITY_RANK_KEY ? undefined : { queryKey: ["admin", "settings"] },
      );
    },
  });
}
