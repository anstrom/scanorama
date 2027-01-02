import { Td } from "../../components/data-table";
import { hostIdentity } from "./identity";
import type { HostResponse } from "./types";

interface ProductProps {
  host: HostResponse;
  kind: "hardware" | "os" | "software";
}

function bestGuess({ host, kind }: ProductProps) {
  const identity = hostIdentity(host);
  return kind === "software" ? identity.software[0]?.shown : identity[kind].shown;
}

/** The best guess for a host's device, OS or software, cut to the width there is. */
export function ProductLabel(props: ProductProps) {
  const guess = bestGuess(props);
  return <span title={guess?.label} className="block max-w-52 truncate">{guess?.label ?? "—"}</span>;
}

export function ProductsCell(props: ProductProps) {
  const guess = bestGuess(props);
  return (
    <Td className={!guess || guess.state === "description" ? "text-text-muted" : "text-text-secondary"}>
      <ProductLabel {...props} />
    </Td>
  );
}
