import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { usePollingPaused } from "../poll";
import { api, apiFetch } from "../client";
import { ApiError } from "../errors";

const BASE = import.meta.env.VITE_API_BASE_URL ?? "/api/v1";
import type { components } from "../types";
import type { DiscoveryMethod } from "../../lib/discovery-methods";

type CreateDiscoveryJobRequest =
  components["schemas"]["handlers.DiscoveryRequest"];

interface DiscoveryListParams {
  page?: number;
  page_size?: number;
  status?: "pending" | "running" | "completed" | "failed";
}

// ── Diff types ────────────────────────────────────────────────────────────────

export interface DiscoveryDiffHost {
  id: string;
  ip_address: string;
  hostname?: string;
  status: string;
  previous_status?: string;
  vendor?: string;
  mac_address?: string;
  last_seen: string;
  first_seen: string;
}

export interface DeviceSuggestion {
  id: string;
  host_id: string;
  device_id: string;
  confidence_score: number;
  confidence_reason?: string;
  dismissed: boolean;
  created_at: string;
}

export interface DiscoveryDiff {
  job_id: string;
  new_hosts: DiscoveryDiffHost[];
  gone_hosts: DiscoveryDiffHost[];
  changed_hosts: DiscoveryDiffHost[];
  unchanged_count: number;
  suggestions: DeviceSuggestion[];
}

// ── Queries ──────────────────────────────────────────────────────────────────

export function useDiscoveryJobs(params: DiscoveryListParams = {}) {
  const paused = usePollingPaused();
  return useQuery({
    queryKey: ["discovery", params],
    queryFn: async () => {
      const { data, error } = await api.GET("/discovery", {
        params: { query: params },
      });
      if (error) throw error;
      return data;
    },
    refetchInterval: paused
      ? false
      : (query) => {
          const jobs = query.state.data?.data ?? [];
          const hasActive = jobs.some(
            (j) => j.status === "pending" || j.status === "running",
          );
          return hasActive ? 3_000 : false;
        },
  });
}

export function useDiscoveryJob(id: string) {
  return useQuery({
    queryKey: ["discovery", id],
    queryFn: async () => {
      const { data, error } = await api.GET("/discovery/{discoveryId}", {
        params: { path: { discoveryId: id } },
      });
      if (error) throw error;
      return data;
    },
    enabled: !!id,
  });
}

// ── Mutations ─────────────────────────────────────────────────────────────────

export function useCreateDiscoveryJob() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateDiscoveryJobRequest) => {
      const { data, error } = await api.POST("/discovery", { body });
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ??
            apiError.error ??
            "Failed to create discovery job.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
    },
  });
}

export function useStartDiscovery() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (discoveryId: string) => {
      const { data, error } = await api.POST("/discovery/{discoveryId}/start", {
        params: { path: { discoveryId } },
      });
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ??
            apiError.error ??
            "Failed to start discovery job.",
        );
      }
      return data;
    },
    // Settled, not success: a refused start or stop (409) means the row
    // is stale, so refresh it either way.
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
    },
  });
}

export function useStopDiscovery() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (discoveryId: string) => {
      const { data, error } = await api.POST("/discovery/{discoveryId}/stop", {
        params: { path: { discoveryId } },
      });
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to stop discovery job.",
        );
      }
      return data;
    },
    // Settled, not success: a refused start or stop (409) means the row
    // is stale, so refresh it either way.
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
    },
  });
}

export function useDiscoveryDiff(jobId: string, enabled = true) {
  return useQuery({
    queryKey: ["discovery", jobId, "diff"],
    queryFn: async (): Promise<DiscoveryDiff> => {
      const res = await apiFetch(`${BASE}/discovery/${jobId}/diff`);
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new ApiError(res.status, body);
      }
      return res.json() as Promise<DiscoveryDiff>;
    },
    enabled: !!jobId && enabled,
  });
}

// ── Compare ───────────────────────────────────────────────────────────────────

export interface DiscoveryCompareDiff {
  run_a_id: string;
  run_b_id: string;
  new_hosts: DiscoveryDiffHost[];
  gone_hosts: DiscoveryDiffHost[];
  changed_hosts: DiscoveryDiffHost[];
  unchanged_count: number;
}

export function useDiscoveryCompare(
  runA: string,
  runB: string,
  enabled = true,
) {
  return useQuery({
    queryKey: ["discovery", "compare", runA, runB],
    queryFn: async (): Promise<DiscoveryCompareDiff> => {
      const res = await apiFetch(
        `${BASE}/discovery/compare?run_a=${encodeURIComponent(runA)}&run_b=${encodeURIComponent(runB)}`,
      );
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new ApiError(res.status, body);
      }
      return res.json() as Promise<DiscoveryCompareDiff>;
    },
    enabled: !!runA && !!runB && enabled,
  });
}

export function useRerunDiscovery() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (job: {
      networks?: string[];
      method?: string;
      name?: string;
    }) => {
      const { data: created, error: createError } = await api.POST(
        "/discovery",
        {
          body: {
            networks: job.networks ?? [],
            method: (job.method ?? "tcp") as DiscoveryMethod,
            name: job.name ? `${job.name} (rerun)` : undefined,
          },
        },
      );
      if (createError) {
        const apiError = createError as { message?: string; error?: string };
        throw new Error(
          apiError.message ??
            apiError.error ??
            "Failed to create discovery job.",
        );
      }
      if (!created?.id) throw new Error("No job ID returned");
      const { error: startError } = await api.POST(
        "/discovery/{discoveryId}/start",
        {
          params: { path: { discoveryId: created.id } },
        },
      );
      if (startError) {
        const apiError = startError as { message?: string; error?: string };
        throw new Error(
          apiError.message ??
            apiError.error ??
            "Failed to start discovery job.",
        );
      }
      return created;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
      queryClient.invalidateQueries({ queryKey: ["networks"] });
    },
  });
}
