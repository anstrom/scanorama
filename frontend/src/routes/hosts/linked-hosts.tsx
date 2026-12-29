import { Link } from "@tanstack/react-router";
import { MetaRow } from "./meta-row";
import type { HostResponse } from "./types";

export function LinkedHosts({ hosts }: { hosts?: HostResponse["linked_hosts"] }) {
  if (!hosts?.length) return null;
  return (
    <MetaRow
      label="Also at"
      value={
        <span className="flex flex-col gap-1">
          {hosts.map(({ id, ip_address, display_name }) => (
            <span key={id}>
              <Link
                to="/hosts"
                search={{ hostId: id }}
                className="font-mono text-accent hover:underline"
              >
                {ip_address}
              </Link>
              {display_name !== ip_address && <span className="ml-2">{display_name}</span>}
            </span>
          ))}
        </span>
      }
    />
  );
}
