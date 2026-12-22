import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { usePollInterval } from "../poll";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

export type DNSZone = components["schemas"]["db.DNSZone"];
export type DNSZoneConfig = components["schemas"]["db.DNSZoneConfig"];
export type DNSZoneRecord = components["schemas"]["db.DNSZoneRecord"];
export type DNSZoneRequest = components["schemas"]["handlers.dnsZoneRequest"];
export type DNSZoneProvider = NonNullable<DNSZone["provider"]>;
export type DNSZoneSyncSummary =
  components["schemas"]["services.DNSZoneSyncSummary"];
export type DNSZoneRecordType = "A" | "AAAA" | "CNAME" | "TXT" | "SRV";

export interface DNSZoneRecordParams {
  page?: number;
  page_size?: number;
  matched?: boolean;
  type?: DNSZoneRecordType;
  search?: string;
}

// Every DNS zone query key starts with this, so one invalidation refreshes
// the list, each zone and its records.
const ZONES_KEY = "dns-zones";

// Host responses carry zone labels, records and the names they give.
const HOSTS_KEY = "hosts";

// The server syncs zones on their own schedule; polling shows the results.
const ZONES_POLL_MS = 30_000;

/** The configured DNS zones, optionally only those scoped to one network. */
export function useDNSZones(networkId?: string) {
  return useQuery({
    queryKey: [ZONES_KEY, "list", networkId ?? null],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/dns-zones", {
        params: { query: networkId ? { network_id: networkId } : {} },
      });
      if (error) throw new ApiError(response.status, error);
      return data?.zones ?? [];
    },
    refetchInterval: usePollInterval(ZONES_POLL_MS),
  });
}

export function useDNSZone(id: string) {
  return useQuery({
    queryKey: [ZONES_KEY, "detail", id],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/dns-zones/{id}", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

/** A page of a zone's synced records. */
export function useDNSZoneRecords(id: string, params: DNSZoneRecordParams = {}) {
  return useQuery({
    queryKey: [ZONES_KEY, "records", id, params],
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/dns-zones/{id}/records",
        { params: { path: { id }, query: params } },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
    refetchInterval: usePollInterval(ZONES_POLL_MS),
  });
}

export function useCreateDNSZone() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: DNSZoneRequest) => {
      const { data, error, response } = await api.POST("/dns-zones", { body });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: [ZONES_KEY] });
    },
  });
}

export function useUpdateDNSZone() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, body }: { id: string; body: DNSZoneRequest }) => {
      const { data, error, response } = await api.PUT("/dns-zones/{id}", {
        params: { path: { id } },
        body,
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      // Another label, name, provider or network changes what hosts show.
      void queryClient.invalidateQueries({ queryKey: [ZONES_KEY] });
      void queryClient.invalidateQueries({ queryKey: [HOSTS_KEY] });
    },
  });
}

export function useDeleteDNSZone() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.DELETE("/dns-zones/{id}", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      // The zone's records are gone, and so are the names they gave hosts.
      void queryClient.invalidateQueries({ queryKey: [ZONES_KEY] });
      void queryClient.invalidateQueries({ queryKey: [HOSTS_KEY] });
    },
  });
}

/**
 * Syncs a zone now and waits for the result. Settled either way, it refreshes
 * the zone (a failure is stored as its last_error) and, on success, the hosts
 * whose display names and aliases the new records change.
 */
export function useSyncDNSZone() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { data, error, response } = await api.POST("/dns-zones/{id}/sync", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: [HOSTS_KEY] });
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: [ZONES_KEY] });
    },
  });
}
