import type { components } from "../../api/types";
import type { HostWithDetails } from "./types";

type DetectionSource = components["schemas"]["handlers.HostProductSummary"]["detection_source"];
type SupportedProduct = components["schemas"]["products.SupportedProduct"];

export type DeviceChoice = { id: string; name: string; model?: string; detectionSource?: DetectionSource };

export function detectionSourceLabel(source: DetectionSource): string | undefined {
  if (source === "mdns") return "Detected from mDNS";
  if (source === "ptr") return "Detected from PTR";
  if (source === "cert_corporation") return "Possible brand · certificate issuer";
  if (source === "cert_issuer") return "Suggested by certificate issuer";
  if (source === "cert") return "Detected from TLS certificate";
  if (source) return `Detected from ${source}`;
}

function modelWords(text: string) {
  return text.normalize("NFKC").toLowerCase().match(/\p{L}+|\p{N}+/gu) ?? [];
}

function startsWithWords(signal: string[], words: string[]) {
  return words.length > 0 && words.every((word, index) => signal[index] === word);
}

export function modelHintSignals(host: HostWithDetails) {
  return [host.hostname, host.mdns_model, ...(host.device_type_evidence ?? [])
    .filter((e) => e.source === "hostname" || e.source === "http_title")
    .map((e) => e.detail)].map((text) => modelWords(text ?? "")).filter((words) => words.length > 0);
}

export function deviceSuggestion(
  host: HostWithDetails,
  products: SupportedProduct[] = [],
): DeviceChoice | undefined {
  const modelSignals = modelHintSignals(host);
  const vendors = [host.vendor, ...(host.device_type_evidence ?? [])
    .filter((e) => e.source === "vendor")
    .map((e) => e.detail)];
  const brandSignals = [...modelSignals, ...vendors.map((vendor) => modelWords(vendor ?? ""))];
  const matches = products.filter((product) => {
    if (product.kind !== "product" || !product.models?.length) return false;
    const brandRow = product.name.trim().toLowerCase() === product.manufacturer.trim().toLowerCase();
    // A family prefix shared by model names needs a matching model or a
    // server-side family rule. A free-form suffix may describe a different device.
    const brands = [product.name, ...product.aliases].map(modelWords).filter((alias) =>
      !product.models?.some((model) => startsWithWords(modelWords(model), alias)),
    );
    return (brandRow && brands.some((alias) =>
      brandSignals.some((signal) => startsWithWords(signal, alias)),
    )) || product.models.map(modelWords).some((model) =>
      model.length > 1 && modelSignals.some((signal) => startsWithWords(signal, model)),
    );
  });
  if (matches.length === 1) {
    const [{ id, name, manufacturer }] = matches;
    return { id, name: manufacturer || name };
  }
}

function abbreviatedModelHint(signal: string[], model: string[]) {
  // Only skip descriptive words inside the model name. Numeric tokens
  // are exact so a hint for one model number cannot lift another.
  let next = 0;
  return model.some((word) => /^\p{N}/u.test(word)) && model.every((word, index) => {
    if (signal[next] === word) {
      next += 1;
      return true;
    }
    return index > 0 && index < model.length - 1 && /^\p{L}/u.test(word);
  });
}

export function prioritizeModels(models: string[], signals: string[][], brand: string) {
  if (!signals.length) return models;
  const brandWords = modelWords(brand);
  const hints = signals.flatMap((signal) =>
    startsWithWords(signal, brandWords) ? [signal, signal.slice(brandWords.length)] : [signal],
  );
  return models.map((model) => {
    const words = modelWords(model);
    const rank = hints.some((hint) => startsWithWords(hint, words)) ? words.length + 1
      : hints.some((hint) => abbreviatedModelHint(hint, words)) ? 1 : 0;
    return { model, rank };
  }).sort((a, b) => b.rank - a.rank).map(({ model }) => model);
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
