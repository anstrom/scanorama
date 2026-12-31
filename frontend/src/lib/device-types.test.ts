// @vitest-environment node
import { Watch } from "lucide-react";
import { describe, it, expect } from "vitest";
import {
  DEVICE_TYPES,
  DEVICE_TYPE_META,
  deviceTypeLabel,
  deviceTypeProvenance,
  isDeviceType,
  toDeviceType,
} from "./device-types";

describe("device type metadata", () => {
  it("lists every backend type once, unknown last", () => {
    expect(DEVICE_TYPES).toHaveLength(26);
    expect(new Set(DEVICE_TYPES).size).toBe(26);
    expect(DEVICE_TYPES[DEVICE_TYPES.length - 1]).toBe("unknown");
    for (const t of DEVICE_TYPES) {
      expect(DEVICE_TYPE_META[t].label).not.toBe("");
    }
  });

  it("recognises valid types only", () => {
    expect(isDeviceType("printer")).toBe(true);
    expect(isDeviceType("Printer")).toBe(false);
    expect(isDeviceType("toaster")).toBe(false);
    expect(isDeviceType(undefined)).toBe(false);
  });

  it("normalises missing or unknown values to unknown", () => {
    expect(toDeviceType("nas")).toBe("nas");
    expect(toDeviceType(null)).toBe("unknown");
    expect(toDeviceType("toaster")).toBe("unknown");
    expect(deviceTypeLabel("virtual_machine")).toBe("Virtual machine");
    expect(deviceTypeLabel("tv_media")).toBe("TV / media");
    expect(deviceTypeLabel(undefined)).toBe("Unknown");
  });

  it("labels wearables and gives them a watch icon", () => {
    expect(deviceTypeLabel("wearable")).toBe("Wearable");
    expect(DEVICE_TYPE_META[toDeviceType("wearable")].icon).toBe(Watch);
  });

  it("labels the household types", () => {
    expect(deviceTypeLabel("appliance")).toBe("Appliance");
    expect(deviceTypeLabel("climate")).toBe("Climate");
    expect(deviceTypeLabel("energy")).toBe("Energy");
  });
});

describe("deviceTypeProvenance", () => {
  it("describes each source", () => {
    expect(deviceTypeProvenance("manual", null)).toBe("Set manually");
    expect(deviceTypeProvenance("inferred", 72)).toBe(
      "Detected automatically (72% confidence)",
    );
    expect(deviceTypeProvenance("inferred", 0)).toBe("Detected automatically");
    expect(deviceTypeProvenance("confirmed")).toBe("Detected automatically, confirmed");
    expect(deviceTypeProvenance(undefined)).toBe("Not classified yet");
  });
});

describe("device_type filter field", () => {
  it("is an enum field offering every device type", async () => {
    const { getFieldMeta, getOperatorsForType } = await import("./filter-expr");
    const meta = getFieldMeta("device_type");
    expect(meta?.type).toBe("enum");
    expect(meta?.values).toEqual(DEVICE_TYPES);
    expect(getOperatorsForType("enum")).toEqual(["is", "is_not"]);
  });
});
