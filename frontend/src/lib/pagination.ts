export const PAGE_SIZES = [25, 50, 100] as const;
export const DEFAULT_PAGE_SIZE = PAGE_SIZES[0];

/** Keep the size selector available when a larger page fits all the rows. */
export function showPagination(totalPages: number, totalItems: number) {
  return totalPages > 1 || totalItems > DEFAULT_PAGE_SIZE;
}
