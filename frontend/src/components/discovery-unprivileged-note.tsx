import { cn } from "../lib/utils";

export const UNPRIVILEGED_DISCOVERY_HINT =
  "nmap had no raw-socket privileges: this run sent TCP connect probes only, " +
  "no ICMP or ARP, and collected no MAC addresses. Grant nmap cap_net_raw " +
  "to fix this.";

// Marks a discovery job that ran without raw sockets (the API's
// unprivileged flag), so a "Ping" or "ARP" run is not mistaken for one that
// sent those probes.
export function DiscoveryUnprivilegedNote({
  unprivileged,
  className,
}: {
  unprivileged?: boolean;
  className?: string;
}) {
  if (!unprivileged) return null;
  return (
    <span
      className={cn("text-[11px] text-warning", className)}
      title={UNPRIVILEGED_DISCOVERY_HINT}
    >
      TCP probes only
    </span>
  );
}
