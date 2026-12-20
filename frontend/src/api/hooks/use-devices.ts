import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import type { components } from "../types";
import { api } from "../client";
import { ApiError, isConflict } from "../errors";

export function useDevices() {
  return useQuery({
    queryKey: ["devices"],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/devices");
      if (error) throw new ApiError(response.status, error);
      return data?.devices ?? [];
    },
  });
}

export function useDevice(id: string) {
  return useQuery({
    queryKey: ["devices", id],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/devices/{id}", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

export function useDeviceDecisions(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "device-decisions", query],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/hosts/{hostId}/device-decisions", {
        params: { path: { hostId }, query },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
  });
}

export function useCreateDevice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: { name: string; notes?: string }) => {
      const { data, error, response } = await api.POST("/devices", { body });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["devices"] });
    },
  });
}

export function useUpdateDevice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ id, body }: { id: string; body: components["schemas"]["db.UpdateDeviceInput"] }) => {
      const { data, error, response } = await api.PUT("/devices/{id}", {
        params: { path: { id } },
        body,
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["devices"] });
    },
  });
}

export function useDeleteDevice() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.DELETE("/devices/{id}", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["devices"] });
      // Deleting a device releases all its addresses.
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
    },
  });
}

export function useAttachHost() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ deviceId, hostId }: { deviceId: string; hostId: string }) => {
      const { error, response } = await api.POST("/devices/{id}/hosts/{host_id}", {
        params: { path: { id: deviceId, host_id: hostId } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["devices"] });
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
    },
  });
}

export function useDetachHost() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ deviceId, hostId }: { deviceId: string; hostId: string }) => {
      const { error, response } = await api.DELETE("/devices/{id}/hosts/{host_id}", {
        params: { path: { id: deviceId, host_id: hostId } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["devices"] });
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
    },
  });
}

export function useAcceptSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.POST("/devices/suggestions/{id}/accept", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    // Another reviewer may have resolved the suggestion while it was open.
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ["devices"] });
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
    },
  });
}

export function useDismissSuggestion() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (id: string) => {
      const { error, response } = await api.POST("/devices/suggestions/{id}/dismiss", {
        params: { path: { id } },
      });
      if (error) throw new ApiError(response.status, error);
    },
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
    },
  });
}

export type DeviceAddressCorrection =
  components["schemas"]["handlers.DeviceAddressCorrectionRequest"];

// Moves the current address to another device, or splits it into a new one.
// A 409 means the reviewed assignment changed, so the caller's view is stale too.
export function useCorrectDeviceAddress() {
  const queryClient = useQueryClient();
  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ["devices"] });
    queryClient.invalidateQueries({ queryKey: ["hosts"] });
    queryClient.invalidateQueries({ queryKey: ["discovery"] });
  };
  return useMutation({
    mutationFn: async ({
      deviceId,
      hostId,
      body,
    }: {
      deviceId: string;
      hostId: string;
      body: DeviceAddressCorrection;
    }) => {
      const { data, error, response } = await api.POST("/devices/{id}/hosts/{host_id}/correct", {
        params: { path: { id: deviceId, host_id: hostId } },
        body,
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: refresh,
    onError: (err) => {
      if (isConflict(err)) refresh();
    },
  });
}

export function useDeviceAssignments(id: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["devices", id, "address-assignments", query],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/devices/{id}/address-assignments", {
        params: { path: { id }, query },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

export function useDeviceObservations(id: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["devices", id, "observations", query],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/devices/{id}/observations", {
        params: { path: { id }, query },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

// Rows are the open ports each scan recorded for this device at the time, not its current state.
export function useDeviceServiceHistory(id: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["devices", id, "service-history", query],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/devices/{id}/service-history", {
        params: { path: { id }, query },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

// Host deletion or retirement can clear an entire review, even for unlinked hosts.
export function useAddressReviews(page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", "address-prefix-reviews", query],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/devices/reviews/address-prefixes", {
        params: { query },
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}
