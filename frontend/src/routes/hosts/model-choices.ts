import type { HostWithDetails } from "./types";

export type DeviceChoice = { id: string; name: string; model?: string };

const devialet = { id: "devialet", name: "Devialet" };

export function deviceSuggestion(host: HostWithDetails): DeviceChoice | undefined {
  const signals = [host.vendor, host.hostname, host.mdns_model, ...(host.device_type_evidence ?? [])
    .filter((e) => e.source === "vendor" || e.source === "hostname" || e.source === "http_title")
    .map((e) => e.detail)];
  if (signals.some((text) => /^(devialet\b|phantom(?:\s*\d{2,3}\s*db)?(?:[.\s-]|$))/i.test(text?.trim() ?? ""))) {
    return devialet;
  }
}

export function matchingModels(models: string[] | undefined, term: string) {
  const key = (text: string) => text.toLowerCase().replace(/\s+/g, "");
  const query = key(term);
  return (models ?? []).filter((model) =>
    key(model).includes(query) ||
    key(model.replace(/^Phantom (I|II|Ultimate) /, "Phantom ")).includes(query)
  );
}
