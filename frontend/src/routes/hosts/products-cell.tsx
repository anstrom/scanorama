import { useState } from "react";
import { Td } from "../../components/data-table";
import { detectionSourceLabel } from "./model-choices";
import { DeviceEvidence } from "./device-evidence";
import { deviceEvidence } from "./observations";
import { productLabel } from "./product-label";
import type { HostResponse } from "./types";

export function ProductsCell({ host, software = false }: {
  host: HostResponse;
  software?: boolean;
}) {
  const [expanded, setExpanded] = useState(false);
  const items = (host.products ?? []).filter((p) =>
    software ? p.kind === "software" : p.kind === "device" || p.kind === "hardware",
  );
  const first = items.find((p) => p.kind === "device") ?? items[0];
  if (!first && !software && host.hardware === "virtual" && !host.is_vip && !host.ip_vacated) {
    const label = host.os_family?.toLowerCase() === "linux" ? "Linux virtual machine" : "Virtual machine";
    return <Td className="text-text-secondary">{label}</Td>;
  }
  const evidence = !software && !first ? deviceEvidence(host) : undefined;
  if (!first) return (
    <Td className="text-text-muted">
      {evidence ? <div className="max-w-52"><DeviceEvidence evidence={evidence} /></div> : "—"}
    </Td>
  );

  const remaining = items.length - 1;
  const detected = detectionSourceLabel(first.detection_source);
  return (
    <Td className="text-text-secondary">
      <div className="min-w-28 max-w-52 wrap-anywhere">
        <div className="flex items-baseline gap-1.5">
          <span title={software ? first.manufacturer : undefined}>{software ? first.name : productLabel(first)}</span>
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
            {items.map((product) => product !== first && (
              <li key={`${product.kind}:${product.product_id}`}>{software ? product.name : productLabel(product)}</li>
            ))}
          </ul>
        )}
      </div>
    </Td>
  );
}
