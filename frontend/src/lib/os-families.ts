import type { OSFamily } from "../api/hooks/use-hosts";

/**
 * The normalized OS families stored in os_family (see internal/osfamily),
 * in display order. A manual OS is one of these.
 */
export const OS_FAMILIES: readonly OSFamily[] = [
  "Linux",
  "Windows",
  "macOS",
  "iOS",
  "Android",
  "BSD",
  "Embedded",
  "Other",
];

/** Whether value is one of the normalized OS families. */
export function isOSFamily(value: string | null | undefined): value is OSFamily {
  return OS_FAMILIES.includes(value as OSFamily);
}

/** The longest manual OS name and version the API accepts. */
export const MAX_OS_NAME = 255;
export const MAX_OS_VERSION = 100;
