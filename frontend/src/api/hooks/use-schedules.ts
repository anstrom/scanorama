import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import {
  createSchedule,
  createSmartScanSchedule,
  deleteSchedule,
  disableSchedule,
  enableSchedule,
  getSchedule,
  listSchedules,
  runSchedule,
  updateSchedule,
  updateSmartScanSchedule,
  type HandlersScheduleRequest,
  type HandlersSmartScanScheduleRequest,
} from "../generated";
import { ApiError } from "../errors";

type CreateScheduleRequest = HandlersScheduleRequest;
export type SmartScanScheduleRequest = HandlersSmartScanScheduleRequest;

interface ScheduleListParams {
  page?: number;
  page_size?: number;
  enabled?: boolean;
  sort_by?: string;
  sort_order?: "asc" | "desc";
}

export function useSchedules(params: ScheduleListParams = {}) {
  return useQuery({
    queryKey: ["schedules", params],
    queryFn: async () => {
      const { data, error, response } = await listSchedules(params);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
  });
}

export function useSchedule(id: string) {
  return useQuery({
    queryKey: ["schedules", id],
    queryFn: async () => {
      const { data, error, response } = await getSchedule(id);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    enabled: !!id,
  });
}

export function useCreateSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: CreateScheduleRequest) => {
      const { data, error, response } = await createSchedule(body);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useUpdateSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      id,
      body,
    }: {
      id: string;
      body: CreateScheduleRequest;
    }) => {
      const { data, error, response } = await updateSchedule(id, body);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useDeleteSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scheduleId: string) => {
      const { error, response } = await deleteSchedule(scheduleId);
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useEnableSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scheduleId: string) => {
      const { data, error, response } = await enableSchedule(scheduleId);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useDisableSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scheduleId: string) => {
      const { data, error, response } = await disableSchedule(scheduleId);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

/** Starts one run of an enabled schedule now, with its stored settings. */
export function useRunSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (scheduleId: string) => {
      const { data, error, response } = await runSchedule(scheduleId);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      // The run updates last_run and the schedule's status.
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useCreateSmartScanSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: SmartScanScheduleRequest) => {
      const { data, error, response } = await createSmartScanSchedule(body);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}

export function useUpdateSmartScanSchedule() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({
      id,
      body,
    }: {
      id: string;
      body: SmartScanScheduleRequest;
    }) => {
      const { data, error, response } = await updateSmartScanSchedule(id, body);
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["schedules"] });
    },
  });
}
