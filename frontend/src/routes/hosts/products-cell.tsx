import { Td } from "../../components/data-table";
import { hostIdentity } from "./identity";
import type { HostResponse } from "./types";

export function ProductsCell({ host, kind }: {
  host: HostResponse;
  kind: "hardware" | "os" | "software";
}) {
  const identity = hostIdentity(host);
  const guess = kind === "software"
    ? identity.software[0]?.shown
    : identity[kind].shown;
  return (
    <Td className={!guess || guess.state === "description" ? "text-text-muted" : "text-text-secondary"}>
      <span title={guess?.label} className="block max-w-52 truncate">{guess?.label ?? "—"}</span>
    </Td>
  );
}
