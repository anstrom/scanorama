import { useState } from "react";
import { DEFAULT_PAGE_SIZE, showPagination } from "../lib/pagination";

/** Local page state for lists that do not store the page in the URL. */
export function usePagination(defaultSize: number = DEFAULT_PAGE_SIZE) {
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(defaultSize);

  const barProps = {
    page,
    pageSize,
    onPrev: () => setPage(page - 1),
    onNext: () => setPage(page + 1),
    onPageSizeChange(size: number) {
      setPageSize(size);
      setPage(1);
    },
  };
  return { page, pageSize, setPage, barProps };
}

/** Page an already filtered and sorted list, including after a row is removed. */
export function useClientPagination<T>(items: readonly T[]) {
  const { page, pageSize, setPage, barProps } = usePagination();
  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  if (page > totalPages) setPage(totalPages);

  return {
    rows: items.slice((page - 1) * pageSize, page * pageSize),
    setPage,
    pagination: showPagination(totalPages, items.length) ? { ...barProps, totalPages } : null,
  };
}
