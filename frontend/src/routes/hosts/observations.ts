import type { HostResponse } from "./types";

// Names identify an instance, and the adapter vendor identifies an interface.
// Neither establishes a device product. Keep raw models distinct from matches.
export function deviceEvidence(host: Partial<HostResponse>) {
  if (host.ip_vacated || host.is_vip || host.device_suggestions_disabled || host.hardware === "virtual") return;
  const model = host.mdns_model?.trim();
  if (!model || /^(unknown|n\/a|none)$/i.test(model)) return;
  const key = (value?: string) => value?.trim().toLowerCase().replace(/\.$/, "");
  const labels = [
    host.hostname, host.display_name, host.custom_name, host.device_name, host.ip_address, host.vendor,
    ...(host.name_candidates?.map((candidate) => candidate.name) ?? []),
  ];
  if (labels.some((label) => key(label) === key(model))) return;
  return { value: model, label: "Last reported mDNS model" };
}
