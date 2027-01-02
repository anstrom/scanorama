import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { Button } from "../../components/button";
import { ConfirmEdit } from "./device-addresses";
import type { HostResponse } from "./types";

export function LinkedHosts({ hosts, joinFrom }: { joinFrom?: string; hosts?: HostResponse["linked_hosts"] }) {
  const [joining, setJoining] = useState<string>();
  /** The address whose question closed last; its button takes the focus back. */
  const [asked, setAsked] = useState<string>();
  if (!hosts?.length) return null;
  const chosen = hosts.find(({ id }) => id === joining);
  return (
    <>
      <span className="inline-flex max-h-16 flex-wrap gap-x-1.5 overflow-y-auto">
        <span>· also at</span>
        {hosts.map(({ id, ip_address, display_name }) => (
          <span key={id} className="inline-flex items-center gap-1"><Link to="/hosts" search={{ hostId: id }} title={display_name}
            className="font-mono text-accent hover:underline">
            {ip_address}
          </Link>
          {joinFrom && !chosen && (
            <Button autoFocus={id === asked} variant="secondary" size="sm" onClick={() => setJoining(id)}>Join</Button>
          )}</span>
        ))}
      </span>
      {/* Below the list, whose height is limited. */}
      {joinFrom && chosen && (
        <div className="basis-full">
          <ConfirmEdit edit={{ ids: [joinFrom, chosen.id] }} address={chosen.ip_address} close={() => {
            setAsked(chosen.id);
            setJoining(undefined);
          }} />
        </div>
      )}
    </>
  );
}
