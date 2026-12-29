import { useState } from "react";
import { DEFAULT_PAGE_SIZE } from "../lib/pagination";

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
