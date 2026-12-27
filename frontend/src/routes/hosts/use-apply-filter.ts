import { useToast } from "../../components/toast-provider";
import { parseFilterParam, serializeFilter, type FilterGroup } from "../../lib/filter-expr";

/** Applies a filter the coverage view built, unless the URL could not hold it. */
export function useApplyFilter(onFilter: (filter: FilterGroup | null) => void) {
  const { toast } = useToast();
  return (filter: FilterGroup | null) => {
    // The URL drops a filter over the size limits, which would list every host.
    if (filter && !parseFilterParam(serializeFilter(filter))) {
      toast.error("The advanced filter is too large to add another condition.");
      return;
    }
    onFilter(filter);
  };
}
