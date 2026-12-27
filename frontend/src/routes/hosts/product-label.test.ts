import { describe, expect, it } from "vitest";
import { productLabel } from "./product-label";

describe("productLabel", () => {
  it.each([
    [
      { name: "Devialet", manufacturer: "Devialet", model: "Phantom I 108 dB" },
      "Devialet Phantom I 108 dB",
    ],
    [
      { name: "Devialet Phantom I (108 dB)", manufacturer: "Devialet", model: "Phantom I 108 dB" },
      "Devialet Phantom I (108 dB)",
    ],
    [
      { name: "Devialet", manufacturer: "Devialet", model: "Devialet Phantom I 108 dB" },
      "Devialet Phantom I 108 dB",
    ],
    [{ name: "WaveBox", manufacturer: "Acme" }, "Acme WaveBox"],
    [{ name: "Devialet", manufacturer: "devialet" }, "Devialet"],
  ])("formats %j as %s", (product, expected) => {
    expect(productLabel(product)).toBe(expected);
  });
});
