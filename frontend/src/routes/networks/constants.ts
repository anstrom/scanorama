import type {
  DbNetwork,
  DbNetworkExclusion,
  HandlersDiscoveryResponse,
  HandlersScheduleResponse,
} from "../../api/generated";

export type NetworkResponse = DbNetwork;
export type NetworkExclusionResponse = DbNetworkExclusion;
export type DiscoveryJobResponse = HandlersDiscoveryResponse;
export type ScheduleResponse = HandlersScheduleResponse;

export const DISCOVERY_PAGE_SIZE = 10;

export const SCHEDULE_TYPE_LABELS: Record<string, string> = {
  scan: "Scan",
  discovery: "Discovery",
  smart_scan: "Smart scan",
};

export { DISCOVERY_METHOD_LABELS } from "../../lib/discovery-methods";
