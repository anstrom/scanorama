import { useQuery } from "@tanstack/react-query";
import { usePollInterval } from "../poll";
import {
  getAddressMap,
  listHostChanges,
  type ServicesAddressCell,
  type ServicesAddressMap,
  type ServicesAddressMapNetwork,
  type ServicesHostChange,
} from "../generated";
import { ApiError } from "../errors";

export type AddressMap = ServicesAddressMap;
export type AddressMapNetwork = ServicesAddressMapNetwork;
export type AddressCell = ServicesAddressCell;
export type HostChange = ServicesHostChange;

const OVERVIEW_POLL_MS = 60_000;

/** Every active network with the state of its addresses. */
export function useAddressMap() {
  return useQuery({
    queryKey: ["networks", "address-map"],
    queryFn: async () => {
      const { data, error, response } = await getAddressMap();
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
      const { data, error, response } = await listHostChanges();
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    refetchInterval: usePollInterval(OVERVIEW_POLL_MS),
  });
}
