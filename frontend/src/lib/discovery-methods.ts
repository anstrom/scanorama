import type { components } from "../api/types";

/**
 * A discovery method name, shared by networks, discovery jobs and schedules.
 * Requests also accept tcp_connect as an alias for tcp; the API stores and
 * returns only these canonical names.
 */
export type DiscoveryMethod = NonNullable<
  components["schemas"]["db.Network"]["discovery_method"]
>;

/** The discovery methods every method picker offers, in the API's order. */
export const DISCOVERY_METHODS: readonly {
  value: DiscoveryMethod;
  label: string;
}[] = [
  { value: "ping", label: "Ping (ICMP echo)" },
  { value: "tcp", label: "TCP" },
  { value: "arp", label: "ARP broadcast" },
  { value: "icmp", label: "ICMP (same probe as Ping)" },
  { value: "dns", label: "DNS sweep (reverse lookup)" },
];

/** Short labels for showing a stored method in tables and detail panels. */
export const DISCOVERY_METHOD_LABELS: Record<string, string> = {
  ping: "Ping",
  tcp: "TCP",
  arp: "ARP",
  icmp: "ICMP",
  dns: "DNS",
};
