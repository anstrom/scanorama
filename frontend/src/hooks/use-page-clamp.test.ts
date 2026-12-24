import { act, renderHook } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";
import { usePageClamp } from "./use-page-clamp";

type Query = Parameters<typeof usePageClamp>[2];

function pages(total_pages: number, isFetching = false): Query {
  return { data: { pagination: { total_pages } }, isFetching };
}

function renderClamp(initial: Query) {
  return renderHook(
    (query: Query) => {
      const [page, setPage] = useState(1);
      usePageClamp(page, setPage, query);
      return { page, setPage };
    },
    { initialProps: initial },
  );
}

describe("usePageClamp", () => {
  it("falls back to the last page when the result shrinks", () => {
    const { result, rerender } = renderClamp(pages(3));
    act(() => result.current.setPage(3));
    expect(result.current.page).toBe(3);
    rerender(pages(2));
    expect(result.current.page).toBe(2);
  });

  it("falls back to page 1 when nothing is left", () => {
    const { result, rerender } = renderClamp(pages(2));
    act(() => result.current.setPage(2));
    rerender(pages(0));
    expect(result.current.page).toBe(1);
  });

  it("keeps the page while loading or refetching", () => {
    const { result, rerender } = renderClamp(pages(2));
    act(() => result.current.setPage(2));
    rerender({ data: undefined, isFetching: true });
    expect(result.current.page).toBe(2);
    // A cached count from before the list grew again.
    rerender(pages(1, true));
    expect(result.current.page).toBe(2);
  });
});
