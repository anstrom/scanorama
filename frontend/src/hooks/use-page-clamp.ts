interface PagedQuery {
  data?: { pagination?: { total_pages?: number } };
  isFetching: boolean;
}

/**
 * Moves a paged list back to its last page when the result shrinks below the
 * current one, such as after deleting the only row of the last page. It waits
 * for a running fetch: a cached page can carry an outdated page count.
 */
export function usePageClamp(
  page: number,
  setPage: (page: number) => void,
  { data, isFetching }: PagedQuery,
) {
  const totalPages = data?.pagination?.total_pages;
  if (isFetching || totalPages === undefined) return;
  const lastPage = Math.max(1, totalPages);
  if (page > lastPage) setPage(lastPage);
}
