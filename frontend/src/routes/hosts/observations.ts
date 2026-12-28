import type { HostResponse } from "./types";

const nameLabels = {
  mdns: "mDNS name",
  snmp: "SNMP name",
  ptr: "Reverse DNS",
} as const;

// Display an observation, never a catalog ID or a value to save automatically.
export function deviceEvidence(host: Partial<HostResponse>, includeAdapter = true) {
  if (host.ip_vacated || host.is_vip || host.device_suggestions_disabled) return;
  const model = host.mdns_model?.trim();
  if (model) return { value: model, label: "Last reported mDNS model" };

  for (const source of ["mdns", "snmp", "ptr"] as const) {
    const candidate = host.name_candidates?.find((c) => c.source === source && c.usable);
    const name = (candidate?.name ?? (host.display_name_source === source ? host.display_name : undefined)
      ?? (!host.name_candidates?.length && host.hostname_source === source ? host.hostname : undefined))?.trim();
    if (name && name !== host.ip_address) return { value: name, label: nameLabels[source] };
  }
  const vendor = host.vendor?.trim();
  if (includeAdapter && vendor && !/^(unknown|randomized mac)$/i.test(vendor)) {
    return { value: vendor, label: "Network adapter vendor" };
  }
}
