// Filter options of the hosts list.

import type { OSFamilyCount } from "../../api/hooks/use-dashboard";
import { OS_FAMILIES } from "../../lib/os-families";

// ── OS family filter options ───────────────────────────────────────────────

/** The os filter value the API maps to hosts with no OS family. */
export const OS_UNKNOWN = "Unknown";

/** The normalized OS families, offered while the stats summary is unavailable. */
const OS_FAMILY_FALLBACK: readonly string[] = OS_FAMILIES;

/**
 * OS filter options: the families hosts actually have (largest first, as the
 * stats summary returns them), then Unknown. Without a summary (loading or
 * failed) every normalized family is offered. The current selection stays
 * listed even if no host has it any more.
 */
export function osFamilyOptions(
  counts: OSFamilyCount[] | undefined,
  selected: string,
): string[] {
  if (!counts) {
    const all = [...OS_FAMILY_FALLBACK];
    if (selected && selected !== OS_UNKNOWN && !all.includes(selected)) all.push(selected);
    return [...all, OS_UNKNOWN];
  }
  const families = counts
    .filter((c) => c.count > 0 && c.family && c.family !== OS_UNKNOWN)
    .map((c) => c.family);
  if (selected && selected !== OS_UNKNOWN && !families.includes(selected)) {
    families.push(selected);
  }
  return [...families, OS_UNKNOWN];
}
