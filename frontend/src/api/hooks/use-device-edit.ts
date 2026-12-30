import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../client";
import { ApiError } from "../errors";

export type DeviceEdit = { ids: string[] } | { id: string; all: boolean };

export function useDeviceEdit() {
  const cache = useQueryClient();
  return useMutation({
    mutationFn: async (edit: DeviceEdit) => {
      const { data, error, response } = "ids" in edit
        ? await api.POST("/hosts/join", { body: { host_ids: edit.ids } })
        : await api.POST("/hosts/{id}/separate", {
            params: { path: { id: edit.id } }, body: { all: edit.all },
          });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    onSuccess: () => cache.invalidateQueries(),
  });
}
