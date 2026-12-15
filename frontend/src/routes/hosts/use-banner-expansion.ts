import { useState } from "react";

/**
 * Which port rows have their banner details open, and which truncated banners
 * are shown in full. The host detail panel owns this so it outlives the
 * Overview tab, which unmounts when another tab is shown.
 */
export function useBannerExpansion() {
  // Expanded port banners: Set of "port-protocol" keys with banner expanded
  const [expandedBanners, setExpandedBanners] = useState<Set<string>>(new Set());

  function toggleBanner(port: number, protocol: string) {
    const key = `${port}-${protocol}`;
    setExpandedBanners((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }

  // Show-more state for truncated banners
  const [expandedRawBanners, setExpandedRawBanners] = useState<Set<string>>(
    new Set(),
  );

  function toggleRawBanner(key: string) {
    setExpandedRawBanners((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }

  return { expandedBanners, toggleBanner, expandedRawBanners, toggleRawBanner };
}

export type BannerExpansion = ReturnType<typeof useBannerExpansion>;
