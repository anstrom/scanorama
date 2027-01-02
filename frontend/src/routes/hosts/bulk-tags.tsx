import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { bulkUpdateTags } from "../../api/generated";
import { ApiError, getErrorMessage } from "../../api/errors";
import { Button } from "../../components/button";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { Dialog } from "./bulk-classify";

export function BulkTagsDialog({ ids, close, done }: { ids: string[]; close: () => void; done: () => void }) {
  const [targets] = useState(ids);
  const [text, setText] = useState("");
  const [remove, setRemove] = useState(false);
  const tags = text.split(",").map((t) => t.trim()).filter(Boolean);
  const cache = useQueryClient();
  const save = useMutation({
    mutationFn: async () => {
      const { error, response } = await bulkUpdateTags({ host_ids: targets, tags, action: remove ? "remove" : "add" });
      if (error) throw new ApiError(response.status, error);
    },
    onSuccess: () => {
      done();
      close();
      void cache.invalidateQueries();
    },
  });
  return (
    <Dialog title="Edit tags" onClose={close}>
      <p>Applies to {targets.length} {targets.length === 1 ? "address" : "addresses"}.</p>
      <select className={cn(controlStyles.field, "block w-full")} aria-label="Action" onChange={(e) => setRemove(e.target.value === "remove")}>
        <option value="add">Add tags</option>
        <option value="remove">Remove tags</option>
      </select>
      <input className={cn(controlStyles.field, "block w-full")} aria-label="Tags" placeholder="Tags separated by commas"
        value={text} onChange={(e) => setText(e.target.value)} />
      {save.isError && <p role="alert">{getErrorMessage(save.error, "Could not update tags.")}</p>}
      <div className="flex justify-end gap-2">
        <Button variant="secondary" onClick={close}>Cancel</Button>
        <Button loading={save.isPending} disabled={!tags.length} onClick={() => save.mutate()}>Apply</Button>
      </div>
    </Dialog>
  );
}
