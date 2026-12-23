import { hostsFilter } from "../../lib/filter-expr";
import type { HostsSearch } from "../hosts/search";

// Hosts-page searches behind the counts on the address map. They follow the
// rule the server counts by: a host is new from newSince on unless it is gone,
// and only older hosts count as answered or not.

export function newHostsSearch(newSince: string): HostsSearch {
  return {
    filter: hostsFilter(
      { field: "first_seen", cmp: "gt", value: newSince },
      { field: "status", cmp: "is_not", value: "gone" },
    ),
  };
}

export function answeredHostsSearch(newSince: string): HostsSearch {
  return {
    status: "up",
    filter: hostsFilter({ field: "first_seen", cmp: "lt", value: newSince }),
  };
}

export function noAnswerHostsSearch(newSince: string): HostsSearch {
  return {
    filter: hostsFilter(
      { field: "status", cmp: "is_not", value: "up" },
      { field: "status", cmp: "is_not", value: "gone" },
      { field: "first_seen", cmp: "lt", value: newSince },
    ),
  };
}

export const GONE_HOSTS_SEARCH: HostsSearch = { status: "gone" };
