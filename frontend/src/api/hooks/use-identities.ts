import {
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import { refreshHostProducts } from "./refresh-host-products";
import { api } from "../client";
import { ApiError } from "../errors";
import type { components } from "../types";

// Mirrors internal/identity. The generated types mark every field optional and
// leave states and verdicts as plain strings; these say what the server sends.

/** Where something was observed: a host, or with a port one of its endpoints. */
export interface IdentitySubject {
  scope: string;
  host_id: string;
  address?: string;
  transport?: string;
  port?: number;
  virtual_host?: string;
}

export type IdentityState =
  | "accepted"
  | "candidate"
  | "disputed"
  | "rejected"
  | "stale"
  | "closed"
  | "retracted";

export interface LifecycleAssessment {
  status: "ended" | "unknown" | "supported";
  reason?: string;
  end_of_life?: string;
  cycle?: string;
  milestone?: string;
  stale?: boolean;
  checked_at?: string;
  provider?: string;
}

export interface IdentityClaim {
  id: string;
  observation_id: string;
  subject: IdentitySubject;
  observed_at: string;
  source: string;
  product: string;
  kind: string;
  component?: string;
  version?: string;
  edition?: string;
  build?: string;
  package_source?: string;
}

export interface CurrentIdentity extends IdentityClaim {
  state: IdentityState;
  reason?: string;
  decision_ids?: string[];
  assessment?: LifecycleAssessment;
}

export interface FindingEvent {
  at: string;
  state: string;
  reason?: string;
  version?: string;
  assessment?: LifecycleAssessment;
}

export interface LifecycleFinding {
  id: string;
  subject: IdentitySubject;
  product: string;
  component?: string;
  milestone?: string;
  /** "open", "needs-review", "resolved" or "withdrawn". */
  state: string;
  /** Oldest first. */
  events?: FindingEvent[] | null;
}

export type IdentityVerdict = "confirmed" | "rejected" | "unknown" | "revoked";

export interface IdentityDecision {
  id: string;
  basis_observation: string;
  component?: string;
  product: string;
  field: string;
  verdict: IdentityVerdict;
  actor: string;
  decided_at: string;
  supersedes?: string;
}

export interface IdentityRecord {
  observation: { id: string; subject: IdentitySubject };
  claims?: IdentityClaim[] | null;
}

export interface HostIdentities {
  current: CurrentIdentity[];
  findings: LifecycleFinding[];
  decisions: IdentityDecision[];
  history: IdentityRecord[];
}

export interface CatalogProduct {
  id: string;
  name: string;
  kind: string;
  vendor: string;
  family?: string;
  model?: string;
  aliases?: string[];
}

export interface IdentityDecisionRequest {
  basis_observation: string;
  product: string;
  component?: string;
  field: "identity";
  verdict: IdentityVerdict;
  supersedes?: string;
}

export interface ManualIdentityRequest {
  product: string;
  version?: string;
}

const CATALOG_STALE_MS = 300_000;

const identitiesKey = (hostId: string) => ["hosts", hostId, "identities"];

/** Go sends a nil slice as null. */
function toIdentities(
  report: components["schemas"]["db.IdentityReport"],
): HostIdentities {
  return {
    current: report.current ?? [],
    findings: report.findings ?? [],
    decisions: report.decisions ?? [],
    history: report.history ?? [],
  } as HostIdentities;
}

export function useHostIdentities(hostId: string) {
  return useQuery({
    queryKey: identitiesKey(hostId),
    enabled: !!hostId,
    queryFn: async () => {
      const { data, error, response } = await api.GET(
        "/hosts/{id}/identities",
        { params: { path: { id: hostId } } },
      );
      if (error) throw new ApiError(response.status, error);
      return toIdentities(data);
    },
  });
}

export function useIdentityCatalog(enabled = true) {
  return useQuery({
    queryKey: ["identity-catalog"],
    enabled,
    staleTime: CATALOG_STALE_MS,
    queryFn: async () => {
      const { data, error, response } = await api.GET("/identity/catalog");
      if (error) throw new ApiError(response.status, error);
      return (data.products ?? []) as CatalogProduct[];
    },
  });
}

/** Both writes answer with the host's new identities. */
async function showSaved(
  queryClient: QueryClient,
  hostId: string,
  saved: HostIdentities,
) {
  const queryKey = identitiesKey(hostId);
  // A request sent before the save would bring the old state back.
  await queryClient.cancelQueries({ queryKey });
  queryClient.setQueryData(queryKey, saved);
  await refreshHostProducts(queryClient, hostId);
}

export function useDecideIdentity(hostId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (decision: IdentityDecisionRequest) => {
      const { data, error, response } = await api.POST(
        "/hosts/{id}/identities/decisions",
        { params: { path: { id: hostId } }, body: decision },
      );
      if (error) throw new ApiError(response.status, error);
      return toIdentities(data);
    },
    onSuccess: (saved) => showSaved(queryClient, hostId, saved),
    // Someone else may have decided first, or only the answer was lost.
    onError: () => {
      void queryClient.invalidateQueries({ queryKey: identitiesKey(hostId) });
    },
  });
}

export function useAddManualIdentity(hostId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (identity: ManualIdentityRequest) => {
      const { data, error, response } = await api.POST(
        "/hosts/{id}/identities/manual",
        { params: { path: { id: hostId } }, body: identity },
      );
      if (error) throw new ApiError(response.status, error);
      return toIdentities(data);
    },
    onSuccess: (saved) => showSaved(queryClient, hostId, saved),
    onError: () => {
      void queryClient.invalidateQueries({ queryKey: identitiesKey(hostId) });
    },
  });
}
