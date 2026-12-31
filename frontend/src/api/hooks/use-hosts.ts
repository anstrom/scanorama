import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  bulkDeleteHosts,
  bulkSetHostDeviceType,
  bulkSetHostOS,
  deleteHost,
  getHost,
  getHostScans,
  listHosts,
  reclassifyAllHostDeviceTypes,
  reclassifyHostDeviceType,
  refreshHostIdentity,
  setHostDeviceType,
  setHostOS,
  updateHost,
  updateHostCustomName,
  type HandlersHostOSRequest,
  type HandlersHostUpdateRequest,
  type ListHostsParams,
} from "../generated";
import { ApiError, isConflict } from "../errors";
import type { DeviceType } from "../../lib/device-types";

type HostListParams = ListHostsParams;

/** A column the host list can sort by. The API also takes `id`, for paging, and `hostname`, which the table does not show. */
export type HostSortColumn = Exclude<NonNullable<HostListParams["sort_by"]>, "id" | "hostname">;

/** Lists hosts. `enabled: false` holds the request until its params are final. */
export function useHosts(
  { enabled = true, ...params }: HostListParams & { enabled?: boolean } = {},
) {
  return useQuery({
    enabled,
    queryKey: ["hosts", params],
    queryFn: async () => {
      const { data, error, response } = await listHosts(params, { cache: "no-store" });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useHost(id: string) {
  return useQuery({
    queryKey: ["hosts", id],
    queryFn: async () => {
      const { data, error, response } = await getHost(id, { cache: "no-store" });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

interface HostScanParams {
  page?: number;
  page_size?: number;
}

export function useHostScans(hostId: string, params: HostScanParams = {}) {
  return useQuery({
    queryKey: ["hosts", hostId, "scans", params],
    queryFn: async () => {
      const { data, error, response } = await getHostScans(hostId, params);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
  });
}

export function useUpdateHost() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      hostId,
      body,
    }: {
      hostId: string;
      body: Pick<
        HandlersHostUpdateRequest,
        "hostname" | "tags" | "notes" | "expected_notes" | "active" | "exclude_scheduled_scans" | "is_vip" | "vip_reason" | "hardware"
      >;
    }) => {
      const { data, error, response } = await updateHost(hostId, body);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["hosts"] }),
    // On a conflict the host shown is out of date: load it before the caller
    // hears of the error, so that it can show what changed.
    onError: (error) =>
      isConflict(error) ? queryClient.invalidateQueries({ queryKey: ["hosts"] }) : undefined,
  });
}

export function useDeleteHost() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (hostId: string) => {
      const { error, response } = await deleteHost(hostId);
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["stats"] });
    },
  });
}

// useUpdateCustomName sets or clears the user-defined display-name override
// for a host via PATCH /hosts/{hostId}/custom-name. Pass null in the body to
// clear the override; the backend also treats whitespace-only strings as a
// clear. Invalidates the ["hosts"] cache so the list + detail views both pick
// up the new display_name on next render.
export function useUpdateCustomName() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      hostId,
      customName,
    }: {
      hostId: string;
      customName: string | null;
    }) => {
      const { data, error, response } = await updateHostCustomName(hostId, {
        custom_name: customName,
      });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
    },
  });
}

// useSetDeviceType sets a manual device type for a host via
// PUT /hosts/{id}/device-type, or clears the override when deviceType is null
// (the backend then re-runs classification). With confirm, deviceType is the
// inferred type the user saw, and it is marked as confirmed; the API answers 409
// when the host has another one by now. A reason is kept with a manual type; the
// API takes none otherwise. Invalidates host and stats queries so labels and the
// counts per device type refresh, also after an error: the shown type may be stale.
export function useSetDeviceType() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      hostId,
      deviceType,
      reason,
      confirm,
    }: {
      hostId: string;
      deviceType: DeviceType | null;
      reason?: string;
      confirm?: true;
    }) => {
      const { data, error, response } = await setHostDeviceType(hostId, { device_type: deviceType, reason, confirm });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSettled: () => invalidateClassification(queryClient),
  });
}

// useRefreshIdentity enqueues an identity_enrichment scan for the host via
// POST /smart-scan/hosts/{hostId}/refresh-identity. The backend runs this
// unconditionally — the button exists for users who want to poke a host
// right now, not for the orchestrator's decision logic. Returns the scan id
// so callers can poll job status if they want.
export function useRefreshIdentity() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (hostId: string) => {
      const { data, error, response } = await refreshHostIdentity(hostId);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: (_data, hostId) => {
      // Name candidates live on the host detail response; invalidate so the
      // Identity tab refetches after the scan lands.
      queryClient.invalidateQueries({ queryKey: ["hosts", hostId] });
    },
  });
}

export function useBulkDeleteHosts() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (ids: string[]) => {
      const { data, error, response } = await bulkDeleteHosts({ ids });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      queryClient.invalidateQueries({ queryKey: ["stats"] });
    },
  });
}

/** The normalized OS families a manual OS can be set to. */
export type OSFamily = NonNullable<
  HandlersHostOSRequest["family"]
>;

/** A manual OS, or "automatic" to hand the OS back to detection. */
export type OSOverride =
  | { name: string; version?: string; reason?: string; family?: never }
  | { family: OSFamily; name?: string; version?: string; reason?: string }
  | "automatic";

/**
 * A change to one host's OS. With confirm, the other fields are the detected OS
 * the user saw, and it is kept as confirmed.
 */
export type HostOSChange =
  | "automatic"
  | { confirm: true; family?: string; name?: string; version?: string };

function hostOSBody(os: HostOSChange) {
  if (os === "automatic") return { automatic: true };
  // The family of a confirmed OS is sent back as the API returned it.
  return os as HandlersHostOSRequest;
}

/**
 * The hosts a bulk action applies to: listed IDs, or every host matching the
 * current list filters (the GET /hosts query parameters).
 */
export type BulkHostScope =
  | { hostIds: string[] }
  | { filters: HostListFilters };

/** The GET /hosts filter parameters, without paging and sorting. */
export type HostListFilters = Omit<
  HostListParams,
  "page" | "page_size" | "sort_by" | "sort_order"
>;

/** The body and query string a bulk request sends for scope. */
export function bulkScope(scope: BulkHostScope): {
  body: { host_ids?: string[]; all_matching?: boolean };
  query: HostListFilters;
} {
  return "hostIds" in scope
    ? { body: { host_ids: scope.hostIds }, query: {} }
    : { body: { all_matching: true }, query: scope.filters };
}

/** Invalidates what a device type or OS change affects. */
export function invalidateClassification(queryClient: ReturnType<typeof useQueryClient>) {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["hosts"] }),
    queryClient.invalidateQueries({ queryKey: ["stats"] }),
  ]);
}

// useReclassifyDeviceType re-runs the device type classifier for one host
// via POST /hosts/{id}/device-type/reclassify. A host with a manual type
// answers 409.
export function useReclassifyDeviceType() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (hostId: string) => {
      const { data, error, response } = await reclassifyHostDeviceType(hostId);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => invalidateClassification(queryClient),
  });
}

// useBulkSetDeviceType sets a manual device type on many hosts, or clears
// their overrides with "automatic", via POST /hosts/bulk/device-type.
export function useBulkSetDeviceType() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      scope,
      deviceType,
    }: {
      scope: BulkHostScope;
      deviceType: DeviceType | "automatic";
    }) => {
      const { body, query } = bulkScope(scope);
      const { data, error, response } = await bulkSetHostDeviceType({ ...body, device_type: deviceType }, query);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => invalidateClassification(queryClient),
  });
}

// useReclassifyAllDeviceTypes starts a background reclassification of every
// inferred or unclassified host matching filters via
// POST /hosts/device-type/reclassify. Returns how many hosts were queued;
// the types change as the run progresses.
export function useReclassifyAllDeviceTypes() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (filters: HostListFilters) => {
      const { data, error, response } = await reclassifyAllHostDeviceTypes(filters);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => invalidateClassification(queryClient),
  });
}

// useSetHostOS confirms the detected OS or restores
// the detected one with "automatic", via PUT /hosts/{id}/os. The device type is
// reclassified too. Confirming answers 409 when the host has another OS by now,
// so an error also refreshes what is shown.
export function useSetHostOS() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ hostId, os }: { hostId: string; os: HostOSChange }) => {
      const { data, error, response } = await setHostOS(hostId, hostOSBody(os));
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSettled: () => invalidateClassification(queryClient),
  });
}

// useBulkSetHostOS sets or clears a manual OS on many hosts via
// POST /hosts/bulk/os.
export function useBulkSetHostOS() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ scope, os }: { scope: BulkHostScope; os: OSOverride }) => {
      const { body, query } = bulkScope(scope);
      const { data, error, response } = await bulkSetHostOS({ ...body, ...(os === "automatic" ? { automatic: true } : os) }, query);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => invalidateClassification(queryClient),
  });
}
