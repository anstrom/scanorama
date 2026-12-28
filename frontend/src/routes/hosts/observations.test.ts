import { describe, expect, it } from "vitest";
import { deviceEvidence } from "./observations";

describe("uncatalogued hardware evidence", () => {
  const host = {
    hostname: "roborock-vacuum-a70", hostname_source: "ptr", vendor: "Example Networks",
  } as const;

  it("labels a reported model or learned name without promoting it to a product", () => {
    expect(deviceEvidence({ ...host, mdns_model: " NewModel1,2 " })).toEqual({
      value: "NewModel1,2", label: "Last reported mDNS model",
    });
    expect(deviceEvidence(host)).toEqual({ value: host.hostname, label: "Reverse DNS" });
    expect(deviceEvidence({ ...host, name_candidates: [
      { name: "broken", source: "mdns", usable: false },
      { name: "speaker.local", source: "mdns", usable: true },
    ] })).toEqual({ value: "speaker.local", label: "mDNS name" });
  });

  it("keeps adapter vendors separate and skips placeholders and unusable names", () => {
    expect(deviceEvidence({ ...host, name_candidates: [
      { name: host.hostname, source: "ptr", usable: false },
    ] })).toEqual({ value: host.vendor, label: "Network adapter vendor" });
    expect(deviceEvidence({ vendor: host.vendor }, false)).toBeUndefined();
    expect(deviceEvidence({ vendor: "Randomized MAC" })).toBeUndefined();
    expect(deviceEvidence({ hostname_source: "cert", hostname: "service.example" })).toBeUndefined();
  });

  it("honors suppression and skips floating or vacated addresses", () => {
    for (const guard of [{ device_suggestions_disabled: true }, { is_vip: true }, { ip_vacated: true }]) {
      expect(deviceEvidence({ ...host, ...guard })).toBeUndefined();
    }
  });
});
