import type { components } from "../../api/types";
import type { HostWithDetails } from "./types";

type DetectionSource = components["schemas"]["handlers.HostProductSummary"]["detection_source"];
type SupportedProduct = components["schemas"]["products.SupportedProduct"];

export type DeviceChoice = { id: string; name: string; model?: string; detectionSource?: DetectionSource };

export function detectionSourceLabel(source: DetectionSource): string | undefined {
  if (source === "mdns") return "Detected from mDNS";
  if (source === "ptr") return "Detected from PTR";
  if (source === "cert") return "Detected from TLS certificate";
}

function modelWords(text: string) {
  return text.normalize("NFKC").toLowerCase().match(/\p{L}+|\p{N}+/gu) ?? [];
}

export function deviceSuggestion(
  host: HostWithDetails,
  products: SupportedProduct[] = [],
): DeviceChoice | undefined {
  const signals = [host.vendor, host.hostname, host.mdns_model, ...(host.device_type_evidence ?? [])
    .filter((e) => e.source === "vendor" || e.source === "hostname" || e.source === "http_title")
    .map((e) => e.detail)].map((text) => modelWords(text ?? ""));
  const matches = products.filter((product) =>
    product.kind === "product" && product.models?.length &&
    product.name.trim().toLowerCase() === product.manufacturer.trim().toLowerCase() &&
    [product.name, ...product.aliases].map(modelWords).some((alias) =>
      alias.length > 0 && signals.some((signal) => alias.every((word, index) => signal[index] === word)),
    ),
  );
  if (matches.length === 1) {
    const [{ id, name }] = matches;
    return { id, name };
  }
}

export function matchingModels(models: string[] | undefined, term: string) {
  const query = modelWords(term);
  const compact = query.join("");
  return (models ?? []).filter((model) => {
    const words = modelWords(model);
    if (words.join("").includes(compact)) return true;

    // An abbreviated query may omit words between the family and model number.
    let next = 0;
    return query.every((word, index) => {
      const last = index === query.length - 1;
      const match = words.findIndex((candidate, position) =>
        position >= next && (candidate === word || (last && candidate.startsWith(word))),
      );
      next = match + 1;
      return match !== -1;
    });
  });
}
