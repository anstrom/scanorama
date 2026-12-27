import { useEffect, useRef } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

const PARAMS = {
  "/scans": "scan",
  "/networks": "network",
  "/profiles": "profile",
} as const;

/**
 * The item a list page shows in its detail panel, kept in the page's search
 * param so links can open it. Opening and closing push a history entry, so
 * Back undoes them; the list keeps its scroll position.
 *
 * openItem and closeItem do nothing once the page has moved on from the item
 * they were created for: a delete or clone that finishes late must not close
 * another item, or bring the user back from another page. openItem returns
 * whether it opened the item.
 */
export function useOpenItem(page: keyof typeof PARAMS) {
  const navigate = useNavigate();
  const param = PARAMS[page];
  const openId = useSearch({ strict: false })[param];
  // null while the page is not mounted.
  const current = useRef<string | null | undefined>(null);
  useEffect(() => {
    current.current = openId;
    return () => {
      current.current = null;
    };
  }, [openId]);

  const openItem = (id: string | undefined) => {
    if (id === openId || current.current !== openId) return false;
    void navigate({
      to: page,
      search: page === "/scans"
        ? (prev) => ({ ...prev, scan: id })
        : id ? { [param]: id } : {},
      resetScroll: false,
    });
    return true;
  };
  return { openId, openItem, closeItem: () => openItem(undefined) };
}
