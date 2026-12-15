import type { components } from "../../api/types";

export type NetworkResponse = components["schemas"]["docs.NetworkResponse"];
export type NetworkExclusionResponse =
  components["schemas"]["docs.NetworkExclusionResponse"];
export type DiscoveryJobResponse = components["schemas"]["docs.DiscoveryJobResponse"];

export const PAGE_SIZE = 25;
export const DISCOVERY_PAGE_SIZE = 10;


export const DISCOVERY_METHOD_LABELS: Record<string, string> = {
  ping: "Ping",
  tcp: "TCP",
  tcp_connect: "TCP Connect",
  arp: "ARP",
  icmp: "ICMP",
};
