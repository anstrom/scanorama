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
  /** The comparison version the reviewer confirmed, not the latest fetched. */
  evidenceVersion: string;
}

// useKeepHostAddressCandidateSeparate records that a conflicting MAC report
// stays apart from the host, via POST
// /hosts/{hostId}/address-candidates/{candidateId}/decision. A changed or differently
// resolved comparison returns 409. A missing host returns 404. Exact retries succeed.
export function useKeepHostAddressCandidateSeparate() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ hostId, candidateId, evidenceVersion }: HostAddressCandidateDecision) => {
      const { error, response } = await api.POST(
        "/hosts/{hostId}/address-candidates/{candidateId}/decision",
        {
          params: { path: { hostId, candidateId } },
          body: { action: "keep_separate", evidence_version: evidenceVersion },
        },
      );
      if (error) throw new ApiError(response.status, error);
    },
    // Settled, not success: a refused decision means the list is out of date.
    onSettled: () => queryClient.invalidateQueries({ queryKey: ["hosts"] }),
  });
}
