import { MetaRow } from "./meta-row";
import type { HostResponse } from "./types";

type Props = {
  host: Pick<HostResponse, "mdns_services" | "mdns_model" | "unrecognized_mdns_types">;
};

export function MDNSServices({ host }: Props) {
  const { mdns_services: services, unrecognized_mdns_types: types } = host;
  return (
    <>
      {!!services?.length && (
        <MetaRow
          label="mDNS services"
          value={
            <span className="flex flex-col gap-1">
              {services.map(({ type, port, model }) => (
                <span key={JSON.stringify([type, port, model])}>
                  <span className="font-mono">{type}:{port}</span>
                  {model && model !== host.mdns_model && <span> · {model}</span>}
                </span>
              ))}
            </span>
          }
        />
      )}
      {!!types?.length && (
        <MetaRow
          label="Unrecognized mDNS types"
          value={
            <span className="flex flex-col gap-1 font-mono">
              {types.map((type) => <span key={type}>{type}</span>)}
            </span>
          }
        />
      )}
    </>
  );
}
