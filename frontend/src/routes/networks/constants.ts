import type { components } from "../../api/types";

export type NetworkResponse = components["schemas"]["db.Network"];
export type NetworkExclusionResponse =
  components["schemas"]["db.NetworkExclusion"];
export type DiscoveryJobResponse = components["schemas"]["handlers.DiscoveryResponse"];
export type ScheduleResponse = components["schemas"]["handlers.ScheduleResponse"];

export const PAGE_SIZE = 25;
export const DISCOVERY_PAGE_SIZE = 10;

export const SCHEDULE_TYPE_LABELS: Record<string, string> = {
  scan: "Scan",
  discovery: "Discovery",
  smart_scan: "Smart scan",
};

export { DISCOVERY_METHOD_LABELS } from "../../lib/discovery-methods";
