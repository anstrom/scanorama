import { useState } from "react";
import { getErrorMessage } from "../../api/errors";
import {
  useClearHostProduct,
  useSetHostProduct,
  type HostProductAnswer,
} from "../../api/hooks/use-products";
import { useToast } from "../../components/toast-provider";
import { useCan } from "../../lib/permissions";
import type { DeviceChoice } from "./model-choices";
import { overLimit } from "../../lib/utils";

export const MAX_REASON_LENGTH = 500;

/** The state and actions behind the user's answer about one host's product. */
export function useProductAnswer(hostId: string) {
  const { toast } = useToast();
  const canSet = useCan("PUT", `/hosts/${hostId}/product`);
  const canClear = useCan("DELETE", `/hosts/${hostId}/product`);
  const set = useSetHostProduct();
  const clear = useClearHostProduct();
  const [editing, setEditing] = useState<DeviceChoice>();
  const [changing, setChanging] = useState(false);
  const [reason, setReason] = useState("");

  const reset = () => {
    setEditing(undefined);
    setChanging(false);
    setReason("");
  };

  // Saving replaces the whole answer, so a change starts from the saved
  // reason rather than dropping it.
  const change = (savedReason = "") => {
    setReason(savedReason);
    setChanging(true);
  };

  const busy = set.isPending || clear.isPending;
  const reasonTooLong = overLimit(reason, MAX_REASON_LENGTH);

  async function save(status: HostProductAnswer["status"], productId?: string, model?: string) {
    if (reasonTooLong) return;
    try {
      await set.mutateAsync({
        hostId,
        answer: {
          status,
          product_id: productId,
          model,
          reason: reason.trim() || undefined,
        },
      });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to save your answer."));
      return;
    }
    reset();
  }

  async function remove() {
    try {
      await clear.mutateAsync(hostId);
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to clear your answer."));
      return;
    }
    reset();
  }

  return {
    editing,
    setEditing,
    canSet,
    canClear,
    busy,
    // Every answer sends the reason, so one that is too long blocks them all.
    cannotSave: busy || reasonTooLong,
    changing,
    change,
    reason,
    setReason,
    cancel: reset,
    save,
    remove,
  };
}

export type ProductAnswerState = ReturnType<typeof useProductAnswer>;
