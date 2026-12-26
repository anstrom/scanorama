import { renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { useGroups } from "../../api/hooks/use-groups";
import { serializeFilter, type FilterGroup } from "../../lib/filter-expr";
import { useActiveFilter } from "./use-active-filter";

vi.mock("../../api/hooks/use-groups", () => ({ useGroups: vi.fn() }));

const id = "50000000-0000-4000-8000-000000000001";
const byGroup = (value: string): FilterGroup => ({
  op: "AND",
  conditions: [{ field: "group", cmp: "is", value }],
});
const link = serializeFilter(byGroup("Servers"));
const showGroups = (result: { data?: object[]; isLoading: boolean }) =>
  vi.mocked(useGroups).mockReturnValue(result as unknown as ReturnType<typeof useGroups>);

it("returns the same filter after a refetch of the groups", () => {
  showGroups({ data: [{ id, name: "Servers", member_count: 1 }], isLoading: false });
  const { result, rerender } = renderHook(() => useActiveFilter(link));
  const before = result.current.activeFilter;
  expect(before).toEqual(byGroup(id));
  showGroups({ data: [{ id, name: "Servers", member_count: 2 }], isLoading: false });
  rerender();
  expect(result.current.activeFilter).toBe(before);
});

it("keeps the name, and stops waiting for its ID, when the groups fail to load", () => {
  showGroups({ data: undefined, isLoading: true });
  const { result, rerender } = renderHook(() => useActiveFilter(link));
  expect(result.current.awaitingGroupId).toBe(true);
  showGroups({ data: undefined, isLoading: false });
  rerender();
  expect(result.current.awaitingGroupId).toBe(false);
  expect(result.current.activeFilter).toEqual(byGroup("Servers"));
});

it("returns no filter without a link", () => {
  showGroups({ data: [], isLoading: false });
  expect(renderHook(() => useActiveFilter(undefined)).result.current.activeFilter).toBeNull();
});
