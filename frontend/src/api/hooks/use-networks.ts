import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { usePollInterval } from "../poll";
import { apiFetch } from "../client";
import {
  createGlobalExclusion,
  createNetwork,
  createNetworkExclusion,
  deleteExclusion,
  deleteNetwork,
  disableNetwork,
  enableNetwork,
  getNetwork,
  getNetworkStats,
  listGlobalExclusions,
  listNetworkExclusions,
  listNetworks,
  renameNetwork,
  startNetworkDiscovery,
  updateNetwork,
  type DbNetwork,
  type HandlersCreateExclusionRequest,
  type HandlersCreateNetworkRequest,
  type HandlersDiscoveryResponse,
  type HandlersPaginationInfo,
  type HandlersUpdateNetworkRequest,
} from "../generated";
import { ApiError } from "../errors";

type CreateNetworkRequest = HandlersCreateNetworkRequest;
type UpdateNetworkRequest = HandlersUpdateNetworkRequest;
type CreateExclusionRequest = HandlersCreateExclusionRequest;

// Not in the generated types: vacuum, the OpenAPI linter, takes an enum value
// "name" for a duplicate of the name parameter.
export type NetworkSortColumn = "name" | "cidr" | "host_count";

interface NetworkListParams {
  page?: number;
  page_size?: number;
  show_inactive?: boolean;
  name?: string;
  sort_by?: NetworkSortColumn;
  sort_order?: "asc" | "desc";
}

// ── Queries ─────────────────────────────────────────────────────────────────────────────────────

export function useNetworks(params: NetworkListParams = {}) {
  return useQuery({
    queryKey: ["networks", params],
    queryFn: async () => {
      const { data, error } = await listNetworks(params);
      if (error) throw error;
      return data;
    },
  });
}

const ALL_NETWORKS_PAGE_SIZE = 100; // the server's maximum

/** Every network, inactive ones included, read page by page. */
export function useAllNetworks() {
  return useQuery({
    queryKey: ["networks", "all"],
    queryFn: async () => {
      const networks: DbNetwork[] = [];
      for (let page = 1; ; page++) {
        const { data, error } = await listNetworks({ page, page_size: ALL_NETWORKS_PAGE_SIZE, show_inactive: true });
        if (error) throw error;
        networks.push(...(data?.data ?? []));
        if (page >= (data?.pagination?.total_pages ?? 1)) return networks;
      }
    },
  });
}

export function useNetwork(id: string) {
  return useQuery({
    queryKey: ["networks", id],
    queryFn: async () => {
      const { data, error } = await getNetwork(id);
      if (error) throw error;
      return data;
    },
    enabled: !!id,
  });
}

export function useNetworkStats() {
  return useQuery({
    queryKey: ["networks", "stats"],
    queryFn: async () => {
      const { data, error } = await getNetworkStats();
      if (error) throw error;
      return data;
    },
    refetchInterval: usePollInterval(30_000),
  });
}

export function useNetworkExclusions(networkId: string) {
  return useQuery({
    queryKey: ["networks", networkId, "exclusions"],
    queryFn: async () => {
      const { data, error } = await listNetworkExclusions(networkId);
      if (error) throw error;
      return data;
    },
    enabled: !!networkId,
  });
}

export function useGlobalExclusions() {
  return useQuery({
    queryKey: ["exclusions", "global"],
    queryFn: async () => {
      const { data, error } = await listGlobalExclusions();
      if (error) throw error;
      return data;
    },
  });
}

// ── Mutations ─────────────────────────────────────────────────────────────────────────────────

export function useCreateNetwork() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateNetworkRequest) => {
      const { data, error } = await createNetwork(body);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to create network.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["networks"] });
    },
  });
}

export function useDeleteNetwork() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (networkId: string) => {
      const { error } = await deleteNetwork(networkId);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to delete network.",
        );
      }
    },
    onSuccess: (_data, networkId) => {
      // Back can return to the deleted network's link; it must not open from
      // cache.
      queryClient.removeQueries({ queryKey: ["networks", networkId] });
      queryClient.invalidateQueries({ queryKey: ["networks"] });
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useEnableNetwork() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (networkId: string) => {
      const { data, error } = await enableNetwork(networkId);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to enable network.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["networks"] });
    },
  });
}

export function useDisableNetwork() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (networkId: string) => {
      const { data, error } = await disableNetwork(networkId);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to disable network.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["networks"] });
    },
  });
}

export function useRenameNetwork() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      networkId,
      newName,
    }: {
      networkId: string;
      newName: string;
    }) => {
      const { data, error } = await renameNetwork(networkId, { new_name: newName });
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to rename network.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["networks"] });
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useCreateNetworkExclusion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      networkId,
      body,
    }: {
      networkId: string;
      body: CreateExclusionRequest;
    }) => {
      const { data, error } = await createNetworkExclusion(networkId, body);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to add exclusion.",
        );
      }
      return data;
    },
    onSuccess: (_data, variables) => {
      queryClient.invalidateQueries({
        queryKey: ["networks", variables.networkId, "exclusions"],
      });
    },
  });
}

export function useCreateGlobalExclusion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateExclusionRequest) => {
      const { data, error } = await createGlobalExclusion(body);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to add exclusion.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["exclusions"] });
    },
  });
}

export function useUpdateNetwork() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      networkId,
      body,
    }: {
      networkId: string;
      body: UpdateNetworkRequest;
    }) => {
      const { data, error } = await updateNetwork(networkId, body);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to update network.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["networks"] });
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useDeleteExclusion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (exclusionId: string) => {
      const { error } = await deleteExclusion(exclusionId);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ?? apiError.error ?? "Failed to delete exclusion.",
        );
      }
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["networks"] });
      queryClient.invalidateQueries({ queryKey: ["exclusions"] });
    },
  });
}

export function useStartNetworkDiscovery() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (networkId: string) => {
      const { data, error } = await startNetworkDiscovery(networkId);
      if (error) {
        const apiError = error as { message?: string; error?: string };
        throw new Error(
          apiError.message ??
            apiError.error ??
            "Failed to start network discovery.",
        );
      }
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
      queryClient.invalidateQueries({ queryKey: ["networks"] });
    },
  });
}

export function useNetworkDiscoveryJobs(
  networkId: string,
  params: { page?: number; page_size?: number } = {},
) {
  return useQuery({
    queryKey: ["networks", networkId, "discovery", params],
    queryFn: async () => {
      const base =
        (import.meta.env.VITE_API_BASE_URL as string | undefined) ?? "/api/v1";
      const url = new URL(
        `${base}/networks/${networkId}/discovery`,
        window.location.origin,
      );
      if (params.page != null)
        url.searchParams.set("page", String(params.page));
      if (params.page_size != null)
        url.searchParams.set("page_size", String(params.page_size));
      const resp = await apiFetch(url.toString());
      if (!resp.ok) {
        throw new ApiError(resp.status, {
          message: "Failed to fetch network discovery jobs",
        });
      }
      return resp.json() as Promise<{
        data?: HandlersDiscoveryResponse[];
        pagination?: HandlersPaginationInfo;
      }>;
    },
    enabled: !!networkId,
    refetchInterval: usePollInterval(10_000),
  });
}

/**
 * Settings for POST /networks/{id}/scan. Omitted fields take the profile's
 * values when profileId is set, otherwise the server defaults (connect scan,
 * ports 1-1024, no OS detection).
 */
export interface NetworkScanSettings {
  profileId?: string;
  scanType?: string;
  ports?: string;
  osDetection?: boolean;
  excludeSlow?: boolean;
}

function networkScanBody(s: NetworkScanSettings): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  if (s.excludeSlow) body.exclude_slow = true;
  if (s.profileId) body.profile_id = s.profileId;
  if (s.scanType) body.scan_type = s.scanType;
  if (s.ports) body.ports = s.ports;
  if (s.osDetection !== undefined) body.os_detection = s.osDetection;
  return body;
}

export function useStartNetworkScan() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      networkId,
      ...settings
    }: { networkId: string } & NetworkScanSettings) => {
      const base =
        (import.meta.env.VITE_API_BASE_URL as string | undefined) ?? "/api/v1";
      const resp = await apiFetch(`${base}/networks/${networkId}/scan`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(networkScanBody(settings)),
      });
      if (!resp.ok) {
        const body = (await resp.json().catch(() => ({}))) as {
          message?: string;
          error?: string;
        };
        throw new Error(
          body.message ?? body.error ?? "Failed to create network scan",
        );
      }
      return resp.json() as Promise<{
        id: string;
        name: string;
        targets: string[];
        status: string;
      }>;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["scans"] });
    },
  });
}
