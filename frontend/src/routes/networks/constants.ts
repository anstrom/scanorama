import type { components } from "../../api/types";

export type NetworkResponse = components["schemas"]["db.Network"];
export type NetworkExclusionResponse =
  components["schemas"]["db.NetworkExclusion"];
export type DiscoveryJobResponse = components["schemas"]["handlers.DiscoveryResponse"];

export const PAGE_SIZE = 25;
export const DISCOVERY_PAGE_SIZE = 10;


export const DISCOVERY_METHOD_LABELS: Record<string, string> = {
  ping: "Ping",
  tcp: "TCP",
  tcp_connect: "TCP Connect",
  arp: "ARP",
  icmp: "ICMP",
};
