import { cn } from "../lib/utils";

export const UNPRIVILEGED_DISCOVERY_HINT =
  "nmap had no raw-socket privileges: this run sent TCP connect probes only, " +
  "no ICMP or ARP, and collected no MAC addresses. Grant nmap cap_net_raw " +
  "to fix this.";

// A remote run's nmap is the other machine's, so the fix is there.
export const REMOTE_UNPRIVILEGED_DISCOVERY_HINT =
  "nmap had no raw-socket privileges on the machine that ran this sweep: it " +
  "sent TCP connect probes only, no ICMP or ARP, and collected no MAC " +
  "addresses. Run discover --local with sudo to fix this.";

// Marks a discovery job that ran without raw sockets (the API's
// unprivileged flag), so a "Ping" or "ARP" run is not mistaken for one that
// sent those probes.
export function DiscoveryUnprivilegedNote({
  unprivileged,
  remote,
  className,
}: {
  unprivileged?: boolean;
  remote?: boolean;
  className?: string;
}) {
  if (!unprivileged) return null;
  return (
    <span
      className={cn("text-[11px] text-warning", className)}
      title={
        remote ? REMOTE_UNPRIVILEGED_DISCOVERY_HINT : UNPRIVILEGED_DISCOVERY_HINT
      }
    >
      TCP probes only
    </span>
  );
}
