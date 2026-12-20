import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError, isConflict, isNotFound } from "../errors";

// useHostAddressCandidates pages through the conflicting MAC reports held for
// a host's address. They stay separate from the host until reviewed; a
// decision invalidates ["hosts"], which covers this key.
export function useHostAddressCandidates(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "address-candidates", query],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/address-candidates",
        { params: { path: { hostId }, query }, signal },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

// useHostAddressDecisions pages through the recorded decisions on conflicting
// MAC reports for a host's address, newest first. Each record is a snapshot
// taken when the decision was made. A new decision invalidates ["hosts"],
// which covers this key.
export function useHostAddressDecisions(hostId: string, page: number) {
  const query = { page, page_size: 5 };
  return useQuery({
    queryKey: ["hosts", hostId, "address-decisions", query],
    queryFn: async ({ signal }) => {
      const { data, error, response } = await api.GET(
        "/hosts/{hostId}/address-decisions",
        { params: { path: { hostId }, query }, signal },
      );
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!hostId,
    staleTime: 30_000,
  });
}

interface DecisionTarget {
  hostId: string;
  candidateId: string;
  /** The comparison version the reviewer confirmed, not the latest fetched. */
  evidenceVersion: string;
}

export type HostAddressCandidateDecision = DecisionTarget & (
  | { action: "merge" | "keep_separate" }
  | {
      action: "replace";
      /** The exact reported MAC the reviewer confirmed as the new occupant. */
      confirmedMac: string;
    }
);

// A merge changes the host's MAC and vendor, and its device gains a MAC.
const mergeAffected = ["hosts", "devices", "discovery", "stats"];

// Replacing retires this host, so it leaves every inventory that lists only
// current hosts, and a new host takes the address.
const currentInventories = [
  "hosts", "devices", "discovery", "stats", "groups", "networks",
  "ports", "services", "tags", "search", "smart-scan", "certificates",
];

// useDecideHostAddressCandidate records a reviewer's decision on a conflicting
// MAC report via POST /hosts/{hostId}/address-candidates/{candidateId}/decision.
// keep_separate leaves the host as it is. merge moves this host's MAC to the
// reported one, accepts the reviewed sightings and records the MAC on the
// host's linked device. replace retires this host with its device link, tags,
// settings and history, and creates a new unlinked host at the address with
// the confirmed MAC. A changed or differently resolved comparison returns
// 409. A missing host returns 404. Exact retries succeed.
export function useDecideHostAddressCandidate() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (decision: HostAddressCandidateDecision) => {
      const { hostId, candidateId, evidenceVersion } = decision;
      const body = decision.action === "replace"
        ? { action: decision.action, evidence_version: evidenceVersion, confirmed_mac: decision.confirmedMac }
        : { action: decision.action, evidence_version: evidenceVersion };
      const { error, response } = await api.POST(
        "/hosts/{hostId}/address-candidates/{candidateId}/decision",
        { params: { path: { hostId, candidateId } }, body },
      );
      if (error) throw new ApiError(response.status, error);
    },
    // Any stale decision may have lost to a replacement by another reviewer.
    onSettled: (_data, error, { action }) => {
      const replaced = action === "replace" || isConflict(error) || isNotFound(error);
      const keys = replaced ? currentInventories
        : action === "merge" ? mergeAffected
        : ["hosts"];
      for (const key of keys) queryClient.invalidateQueries({ queryKey: [key] });
    },
  });
}
