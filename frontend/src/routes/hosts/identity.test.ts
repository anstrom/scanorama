import { expect, it } from "vitest";
import { hostIdentity } from "./identity";

it("has no shown guesses while the host loads", () => {
  const identity = hostIdentity({});
  expect(identity.hardware.shown).toBeNull();
  expect(identity.os.shown).toBeNull();
  expect(identity.software).toEqual([]);
});
