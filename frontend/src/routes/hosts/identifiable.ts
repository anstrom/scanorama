import type { HostWithDetails } from "./types";

/**
 * A current, unassigned host with a full IP and a reviewed identity revision
 * (zero included) can be identified. Everything else is history or needs
 * another review first.
 */
export function isIdentifiable(h: HostWithDetails): boolean {
  return (
    !!h.id &&
    !h.device_id &&
    !h.retired_at &&
    !h.stored_ip &&
    !!h.ip_address &&
    typeof h.identity_revision === "number"
  );
}
