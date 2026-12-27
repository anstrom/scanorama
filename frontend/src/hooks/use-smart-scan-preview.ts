import { useLayoutEffect, useMemo, useRef, useState } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import { getErrorMessage } from "../api/errors";
import { useSmartScanStage, useSmartScanSuggestions } from "../api/hooks/use-smart-scan";
import { smartEligibleCount } from "../components/scan-how";
import { useToast } from "../components/toast-provider";

const PREVIEW_ERROR = "Could not load the Smart Scan preview.";

export function useHostSmartScanPreview(hostId?: string) {
  const { refetch } = useSmartScanStage(hostId ?? "", false);
  return useSmartScanPreview(hostId, refetch, (stage) => {
    if (!stage.stage) throw new Error(PREVIEW_ERROR);
    if (stage.stage === "skip") {
      return stage.reason ? `No scan needed — ${stage.reason}.` : "No scan needed.";
    }
  });
}

export function useNetworkSmartScanPreview(cidr?: string) {
  const { refetch } = useSmartScanSuggestions(false, cidr);
  return useSmartScanPreview(cidr, refetch, (summary) =>
    smartEligibleCount(summary) === 0 ? "No Smart Scan suggestions for this network." : undefined,
  );
}

type PreviewScope = { target: string | undefined };

function useSmartScanPreview<T extends object>(
  target: string | undefined,
  refetch: UseQueryResult<T>["refetch"],
  noActionMessage: (data: T) => string | undefined,
) {
  const { toast } = useToast();
  const scope = useMemo(() => ({ target }), [target]);
  const pending = useRef<PreviewScope | null>(null);
  const [state, setState] = useState<{ scope: PreviewScope; preview?: T } | null>(null);
  const current = state?.scope === scope ? state : null;

  // Ignore a late response when the selected target changes or the panel closes.
  useLayoutEffect(() => () => {
    pending.current = null;
  }, [scope]);

  function closePreview() {
    setState((value) => value?.scope === scope ? null : value);
  }

  async function requestPreview() {
    if (!scope.target || pending.current) return;
    pending.current = scope;
    setState({ scope });

    try {
      // A failed refetch can leave cached data in the query. Only use this
      // request's successful result to decide whether to show a preview.
      const { data, isSuccess } = await refetch({ throwOnError: true });
      if (pending.current !== scope) return;
      if (!isSuccess || !data) throw new Error(PREVIEW_ERROR);

      const message = noActionMessage(data);
      if (message) {
        closePreview();
        toast.success(message);
      } else {
        setState({ scope, preview: data });
      }
    } catch (err) {
      if (pending.current !== scope) return;
      closePreview();
      toast.error(getErrorMessage(err, PREVIEW_ERROR));
    } finally {
      if (pending.current === scope) pending.current = null;
    }
  }

  return {
    requestPreview,
    closePreview,
    preview: current?.preview,
    isLoading: !!current && !current.preview,
  };
}
