import { MetaRow } from "./meta-row";
import type { HostResponse } from "./types";

type Props = { host: Pick<HostResponse, "mdns_services" | "mdns_model"> };

export function MDNSServices({ host }: Props) {
  if (!host.mdns_services?.length) return null;
  return (
    <MetaRow
      label="mDNS services"
      value={
        <span className="flex flex-col gap-1">
          {host.mdns_services.map(({ type, port, model }) => (
            <span key={JSON.stringify([type, port, model])}>
              <span className="font-mono">{type}:{port}</span>
              {model && model !== host.mdns_model && <span> · {model}</span>}
            </span>
          ))}
        </span>
      }
    />
  );
}
