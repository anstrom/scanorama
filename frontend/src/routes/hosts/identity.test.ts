import { expect, it } from "vitest";
import { identityCase } from "../../test/identity";
import { bestGuess } from "./identity";

const { hardware, os } = identityCase("hint-only");
const conflict = { ...hardware, suggestion_state: "conflicting" as const, description: "Example · Router" };

it.each(["accepted", "reported"] as const)("prefers the %s answer to candidates", (state) => {
  expect(bestGuess({ ...conflict, state, label: "Reader" })?.label).toBe("Reader");
  expect(bestGuess({ ...conflict, state, label: null })).toBeUndefined();
  expect(bestGuess({ ...os, state, family: "Linux", version: "6" })?.label).toBe("Linux 6");
});

it("uses the last named choice even when an unnamed choice follows", () => {
  const answer = identityCase("merge-disputes-choices-forward").hardware;
  const last = answer.choices.at(-1)!;
  expect(bestGuess({ ...answer, choices: [...answer.choices, { ...last, label: null }] })?.label).toBe(last.label);
  expect(bestGuess({ ...answer, choices: [] })).toBeUndefined();
});

it("respects an explicit unknown even with a candidate and description", () => {
  expect(bestGuess({ ...conflict, state: "unknown" })).toBeUndefined();
});

it.each(["conflicting", "hidden", "available", "empty"] as const)("keeps server order for %s candidates", (suggestion_state) => {
  const first = conflict.suggestions[0];
  expect(bestGuess({ ...conflict, suggestion_state, suggestions: [first, { ...first, label: "Other" }] })?.target).toBe(first);
});

it("shows a muted maker without repeating Type or inventing one from the adapter", () => {
  const answer = { ...conflict, suggestions: [] };
  expect(bestGuess(answer, "router")).toEqual({ from: "description", label: "Example" });
  expect(bestGuess({ ...answer, description: "Router" }, "router")).toBeUndefined();
  expect(bestGuess({ ...answer, description: undefined })).toBeUndefined();
});
