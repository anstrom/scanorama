import { useMemo } from "react";
import { useGroups } from "../../api/hooks/use-groups";
import {
  hasGroupName,
  parseFilterParam,
  resolveGroupNames,
  type FilterGroup,
} from "../../lib/filter-expr";

/**
 * The advanced filter in ?filter=, with the ID for each group it names: links
 * made before the builder sent IDs hold names, which the API rejects. While
 * the groups load, `awaitingGroupId` tells that a name is yet to be replaced.
 */
export function useActiveFilter(encoded: string | undefined) {
  const { data: allGroups = [], isLoading } = useGroups();
  const linked = useMemo(() => parseFilterParam(encoded), [encoded]);
  // The filter builder drops unapplied edits when it gets a new object, so
  // return the same one until the filter itself changes, not on each refetch
  // of the groups.
  const resolved = JSON.stringify(linked && resolveGroupNames(linked, allGroups));
  const activeFilter = useMemo(() => JSON.parse(resolved) as FilterGroup | null, [resolved]);
  const awaitingGroupId = isLoading && activeFilter !== null && hasGroupName(activeFilter);
  return { activeFilter, awaitingGroupId, allGroups };
}
