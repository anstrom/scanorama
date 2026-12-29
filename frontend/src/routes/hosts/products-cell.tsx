import { Td } from "../../components/data-table";
import { bestGuess, hostIdentity, softwareRows } from "./identity";
import type { HostResponse } from "./types";

export function ProductsCell({ host, kind }: {
  host: HostResponse;
  kind: "hardware" | "os" | "software";
}) {
  const identity = hostIdentity(host);
  const guess = kind === "software"
    ? softwareRows(identity).map((item) => bestGuess(item)).find(Boolean)
    : bestGuess(identity[kind], host.device_type);
  return (
    <Td className={!guess || guess.from === "description" ? "text-text-muted" : "text-text-secondary"}>
      <span title={guess?.label} className="block max-w-52 truncate">{guess?.label ?? "—"}</span>
    </Td>
  );
}
