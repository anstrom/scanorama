import { Link } from "@tanstack/react-router";
import type { HostResponse } from "./types";

export function LinkedHosts({ hosts }: { hosts?: HostResponse["linked_hosts"] }) {
  if (!hosts?.length) return null;
  return (
    <span className="inline-flex max-h-16 flex-wrap gap-x-1.5 overflow-y-auto">
      <span>· also at</span>
      {hosts.map(({ id, ip_address, display_name }) => (
        <Link key={id} to="/hosts" search={{ hostId: id }} title={display_name}
          className="font-mono text-accent hover:underline">
          {ip_address}
        </Link>
      ))}
    </span>
  );
}
