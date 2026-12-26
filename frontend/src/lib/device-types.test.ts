// @vitest-environment node
import { describe, it, expect } from "vitest";
import {
  DEVICE_TYPES,
  DEVICE_TYPE_META,
  deviceTypeForHosts,
  deviceTypeLabel,
  deviceTypeProvenance,
  isDeviceType,
  toDeviceType,
} from "./device-types";

describe("device type metadata", () => {
  it("lists every backend type once, unknown last", () => {
    expect(DEVICE_TYPES).toHaveLength(22);
    expect(new Set(DEVICE_TYPES).size).toBe(22);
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
    expect(deviceTypeLabel("tv_media")).toBe("TV / media");
    expect(deviceTypeLabel(undefined)).toBe("Unknown");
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

describe("deviceTypeForHosts", () => {
  it("returns unknown for a device without hosts", () => {
    expect(deviceTypeForHosts([])).toEqual({ type: "unknown", source: null });
  });

  it("prefers a manual type over more common inferred ones", () => {
    expect(
      deviceTypeForHosts([
        { device_type: "phone", device_type_source: "inferred" },
        { device_type: "phone", device_type_source: "inferred" },
        { device_type: "tablet", device_type_source: "manual" },
      ]),
    ).toEqual({ type: "tablet", source: "manual" });
  });

  it("prefers a confirmed type over inferred ones, and a manual one over it", () => {
    const hosts = [
      { device_type: "phone", device_type_source: "inferred" },
      { device_type: "phone", device_type_source: "inferred" },
      { device_type: "laptop", device_type_source: "confirmed" },
    ];
    expect(deviceTypeForHosts(hosts)).toEqual({ type: "laptop", source: "confirmed" });
    expect(
      deviceTypeForHosts([...hosts, { device_type: "tablet", device_type_source: "manual" }]),
    ).toEqual({ type: "tablet", source: "manual" });
  });

  it("picks the most common classified type and ignores unknown", () => {
    expect(
      deviceTypeForHosts([
        { device_type: "unknown" },
        { device_type: "unknown" },
        { device_type: "laptop", device_type_source: "inferred" },
        { device_type: "workstation", device_type_source: "inferred" },
        { device_type: "laptop", device_type_source: "inferred" },
      ]),
    ).toEqual({ type: "laptop", source: "inferred" });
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
