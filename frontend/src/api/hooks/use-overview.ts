import { useQuery } from "@tanstack/react-query";
import { usePollInterval } from "../poll";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

export type AddressMap = components["schemas"]["services.AddressMap"];
export type AddressMapNetwork = components["schemas"]["services.AddressMapNetwork"];
export type AddressCell = components["schemas"]["services.AddressCell"];
export type HostChange = components["schemas"]["services.HostChange"];

const OVERVIEW_POLL_MS = 60_000;

/** Every active network with the state of its addresses. */
export function useAddressMap() {
  return useQuery({
    queryKey: ["networks", "address-map"],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/networks/address-map");
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    refetchInterval: usePollInterval(OVERVIEW_POLL_MS),
  });
}

/** Hosts found, marked gone or seen again in the last 7 days, newest first. */
export function useHostChanges() {
  return useQuery({
    queryKey: ["hosts", "changes"],
    queryFn: async () => {
      const { data, error, response } = await api.GET("/hosts/changes");
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    refetchInterval: usePollInterval(OVERVIEW_POLL_MS),
  });
}
