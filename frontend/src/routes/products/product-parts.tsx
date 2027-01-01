import { Link } from "@tanstack/react-router";
import type { CatalogProduct } from "../../api/hooks/use-catalog";

export function HostCount({ product, count, detail }: { product: CatalogProduct; count?: number; detail?: boolean }) {
  if (count === undefined) return <span className="text-text-muted">{detail ? "Host count unavailable" : "—"}</span>;
  const label = `${count} ${count === 1 ? "host" : "hosts"}`;
  if (!count && !detail) return <span className="text-text-muted">0</span>;
  if (product.source !== "bundled" && !product.host_filter) return <span>{detail ? label : count}</span>;
  return (
    <Link to="/hosts" search={{ product: product.host_filter ?? product.id }}
      aria-label={`${label} with ${product.name}`}
      className="font-medium tabular-nums text-accent hover:underline"
      onClick={(event) => event.stopPropagation()}>
      {detail ? label : count}
    </Link>
  );
}

export function AddedByYou() {
  return <span className="font-normal text-xs whitespace-nowrap text-text-muted">added by you</span>;
}
