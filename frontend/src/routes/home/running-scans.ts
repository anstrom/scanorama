// Which networks on the map a running scan is working on.
import type { AddressMapNetwork } from "../../api/hooks/use-overview";
import type { components } from "../../api/types";

type Scan = components["schemas"]["handlers.ScanResponse"];

const IPV4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})(?:\/(\d{1,2}))?$/;
const IPV4_BITS = 32;

/** The first and last address of an IPv4 address or network, as numbers. */
function ipv4Range(text: string): [number, number] | null {
  const match = IPV4.exec(text);
  if (!match) return null;
  const address = match.slice(1, 5).reduce((n, octet) => n * 256 + Number(octet), 0);
  const size = 2 ** (IPV4_BITS - Number(match[5] ?? IPV4_BITS));
  const first = Math.floor(address / size) * size;
  return [first, first + size - 1];
}

function covers(cidr: string, target: string): boolean {
  if (cidr === target) return true;
  const a = ipv4Range(cidr);
  const b = ipv4Range(target);
  return a !== null && b !== null && a[0] <= b[1] && b[0] <= a[1];
}

/**
 * IDs of the networks that running scans were started for or have targets in.
 * A host name does not tell which network it is on. IPv6 targets are only
 * matched as a whole network, not as an address or a part of one.
 */
export function networksBeingScanned(
  networks: readonly AddressMapNetwork[],
  scans: readonly Scan[],
): Set<string> {
  const running = scans.filter((s) => s.status === "running");
  return new Set(
    networks
      .filter((n) =>
        running.some(
          (s) =>
            (s.network_id !== undefined && s.network_id === n.id) ||
            (s.targets ?? []).some((t) => covers(n.cidr ?? "", t)),
        ),
      )
      .map((n) => n.id ?? ""),
  );
}
