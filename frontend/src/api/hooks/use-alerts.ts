import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  createAlertRule,
  deleteAlertRule,
  listAlertRules,
  listHostAlertRules,
  updateAlertRule,
  type DbAlertRule,
  type HandlersCreateAlertRuleRequest,
  type HandlersUpdateAlertRuleRequest,
} from "../generated";

// ── Types ─────────────────────────────────────────────────────────────────────

export type AlertRule = DbAlertRule;
export type CreateAlertRuleBody = HandlersCreateAlertRuleRequest;
export type UpdateAlertRuleBody = HandlersUpdateAlertRuleRequest;

// ── Query keys ────────────────────────────────────────────────────────────────

const ALERTS_KEY = ["alerts"] as const;
const hostAlertsKey = (hostID: string) => ["alerts", "host", hostID] as const;

// ── Hooks ─────────────────────────────────────────────────────────────────────

export function useAlertRules() {
  return useQuery({
    queryKey: ALERTS_KEY,
    queryFn: async () => {
      const { data, error } = await listAlertRules();
      if (error) throw error;
      return data?.alert_rules ?? [];
    },
    staleTime: 30_000,
  });
}

export function useHostAlertRules(hostID: string) {
  return useQuery({
    queryKey: hostAlertsKey(hostID),
    queryFn: async () => {
      const { data, error } = await listHostAlertRules(hostID);
      if (error) throw error;
      return data?.alert_rules ?? [];
    },
    enabled: !!hostID,
    staleTime: 30_000,
  });
}

export function useCreateAlertRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateAlertRuleBody) => {
      const { data, error } = await createAlertRule(body);
      if (error) throw error;
      return data;
    },
    onSuccess: (_data, vars) => {
      queryClient.invalidateQueries({ queryKey: ALERTS_KEY });
      if (vars.host_id) {
        queryClient.invalidateQueries({
          queryKey: hostAlertsKey(vars.host_id),
        });
      }
    },
  });
}

export function useUpdateAlertRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      id,
      body,
    }: {
      id: string;
      body: UpdateAlertRuleBody;
    }) => {
      const { data, error } = await updateAlertRule(id, body);
      if (error) throw error;
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ALERTS_KEY });
    },
  });
}

export function useDeleteAlertRule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ id }: { id: string; hostID?: string }) => {
      const { error } = await deleteAlertRule(id);
      if (error) throw error;
    },
    onSuccess: (_data, { hostID }) => {
      queryClient.invalidateQueries({ queryKey: ALERTS_KEY });
      if (hostID) {
        queryClient.invalidateQueries({ queryKey: hostAlertsKey(hostID) });
      }
    },
  });
}
