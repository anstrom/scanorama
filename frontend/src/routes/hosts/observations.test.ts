import { describe, expect, it } from "vitest";
import { deviceEvidence } from "./observations";

describe("uncatalogued hardware evidence", () => {
  it("shows a distinct reported model without assigning a product", () => {
    expect(deviceEvidence({ mdns_model: " NewModel1,2 " })).toEqual({
      value: "NewModel1,2", label: "Last reported mDNS model",
    });
  });

  it("does not use a network name or adapter manufacturer as a device", () => {
    const host = {
      hostname: "den.local", display_name: "Living Room", display_name_source: "ptr",
      vendor: "Example Networks", name_candidates: [{ source: "mdns", usable: true, name: "Speaker" }],
    } as const;
    for (const mdns_model of [undefined, "  living ROOM ", "den.local.", "Speaker", "Example Networks", "unknown"]) {
      expect(deviceEvidence({ ...host, name_candidates: [...host.name_candidates], mdns_model })).toBeUndefined();
    }
  });

  it("skips suppressed, virtual, floating and vacated hosts", () => {
    for (const guard of [{ device_suggestions_disabled: true }, { is_vip: true }, { ip_vacated: true },
      { hardware: "virtual" as const }]) {
      expect(deviceEvidence({ mdns_model: "Receiver42,1", ...guard })).toBeUndefined();
    }
  });
});
