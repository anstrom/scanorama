import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { getErrorMessage } from "../api/errors";
import { useSmartScanSuggestions, type SuggestionSummary } from "../api/hooks/use-smart-scan";
import { smartEligibleCount } from "../components/scan-how";
import { useToast } from "../components/toast-provider";

const PREVIEW_ERROR = "Could not load the Smart Scan preview.";

type PreviewScope = { target: string | undefined };

/** The preview a network's Smart Scan shows before it queues anything. */
export function useNetworkSmartScanPreview(target?: string) {
  const { refetch } = useSmartScanSuggestions(false, target);
  const { toast } = useToast();
  const scope = useMemo(() => ({ target }), [target]);
  const pending = useRef<PreviewScope | null>(null);
  const [state, setState] = useState<{ scope: PreviewScope; preview?: SuggestionSummary } | null>(null);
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

      if (smartEligibleCount(data) === 0) {
        closePreview();
        toast.success("No Smart Scan suggestions for this network.");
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
