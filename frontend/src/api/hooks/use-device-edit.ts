import { useMutation, useQueryClient } from "@tanstack/react-query";
import { joinHosts, separateHost } from "../generated";
import { ApiError } from "../errors";

export type DeviceEdit = { ids: string[] } | { id: string; all: boolean };

export function useDeviceEdit() {
  const cache = useQueryClient();
  return useMutation({
    mutationFn: async (edit: DeviceEdit) => {
      const { data, error, response } = "ids" in edit
        ? await joinHosts({ host_ids: edit.ids })
        : await separateHost(edit.id, { all: edit.all });
      if (error) throw new ApiError(response.status, error);
      return data;
    },
    // Not awaited: the reload can remove the row that asked for the edit, and
    // with it the callbacks that close its form.
    onSuccess: () => { void cache.invalidateQueries(); },
  });
}
