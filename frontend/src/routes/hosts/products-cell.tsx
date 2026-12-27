import { useState } from "react";
import { Td } from "../../components/data-table";
import { detectionSourceLabel } from "./model-choices";
import { productLabel } from "./product-label";
import type { HostResponse } from "./types";

export function ProductsCell({ products = [] }: { products?: HostResponse["products"] }) {
  const [expanded, setExpanded] = useState(false);
  const firstIndex = Math.max(0, products.findIndex((product) => product.kind === "device"));
  const first = products[firstIndex];
  if (!first) return <Td className="text-text-muted">—</Td>;

  const remaining = products.length - 1;
  const detected = detectionSourceLabel(first.detection_source);
  return (
    <Td className="text-text-secondary">
      <div className="min-w-28 max-w-52 wrap-anywhere">
        <div className="flex items-baseline gap-1.5">
          <span>{productLabel(first)}</span>
          {remaining > 0 && (
            <button
              type="button"
              aria-expanded={expanded}
              aria-label={`+${remaining} more ${remaining === 1 ? "product" : "products"}`}
              onClick={(event) => {
                event.stopPropagation();
                setExpanded((open) => !open);
              }}
              className="shrink-0 cursor-pointer rounded px-1 text-accent hover:bg-accent/10"
            >
              +{remaining}
            </button>
          )}
        </div>
        {detected && <div className="text-[11px] text-text-muted">{detected}</div>}
        {expanded && remaining > 0 && (
          <ul className="mt-1 space-y-0.5">
            {products.map((product, index) => index !== firstIndex && (
              <li key={`${product.kind}:${product.product_id}`}>{productLabel(product)}</li>
            ))}
          </ul>
        )}
      </div>
    </Td>
  );
}
