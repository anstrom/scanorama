import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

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

export interface HostAddressCandidateDecision {
  hostId: string;
  candidateId: string;
  action: "merge" | "keep_separate";
  /** The comparison version the reviewer confirmed, not the latest fetched. */
  evidenceVersion: string;
}

// useDecideHostAddressCandidate records a reviewer's decision on a conflicting
// MAC report via POST /hosts/{hostId}/address-candidates/{candidateId}/decision.
// keep_separate leaves the host as it is. merge moves this host's MAC to the
// reported one, accepts the reviewed sightings and records the MAC on the
// host's linked device. A changed or differently resolved comparison returns
// 409. A missing host returns 404. Exact retries succeed.
export function useDecideHostAddressCandidate() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ hostId, candidateId, action, evidenceVersion }: HostAddressCandidateDecision) => {
      const { error, response } = await api.POST(
        "/hosts/{hostId}/address-candidates/{candidateId}/decision",
        {
          params: { path: { hostId, candidateId } },
          body: { action, evidence_version: evidenceVersion },
        },
      );
      if (error) throw new ApiError(response.status, error);
    },
    // Settled, not success: a refused decision means the list is out of date,
    // and a refused merge may have lost to one that changed the MAC.
    onSettled: (_data, _error, { action }) => {
      queryClient.invalidateQueries({ queryKey: ["hosts"] });
      if (action !== "merge") return;
      // The host's MAC and vendor change and its device gains a MAC.
      queryClient.invalidateQueries({ queryKey: ["devices"] });
      queryClient.invalidateQueries({ queryKey: ["discovery"] });
      queryClient.invalidateQueries({ queryKey: ["stats"] });
    },
  });
}
