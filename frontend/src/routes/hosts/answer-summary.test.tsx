import { render, screen } from "@testing-library/react";
import { it, expect } from "vitest";
import { AnswerSummary } from "./answer-summary";
import type { Answer } from "./identity";

it.each([
  ["dns.reverse", "Reverse DNS", false],
  ["dns.reverse", "Reverse DNS", true],
  ["mdns.name", "mDNS name", false],
  ["mdns.name", "mDNS name", true],
] as const)("shows %s as %s with an open port (detailed=%s)", (source, label, detailed) => {
  const observed = "2026-01-01T12:00:00Z";
  const answer: Answer = {
    state: "accepted", scope: { type: "host" }, source: "observed", label: "Apple Watch",
    product_id: "apple-watch", shown: null, support: "not-assessed", suggestion_state: "empty",
    suggestions: [], rejected: [], choices: [], decision_ids: [],
    evidence: { source, state: "fresh", observed_at: observed, open_port: "62078/tcp" },
  };
  const { container } = render(<AnswerSummary answer={answer} device detailed={detailed} />);
  const expected = `${label} + open port 62078/tcp`;
  if (detailed) {
    const stamp = container.querySelector("time");
    expect(stamp).toHaveAttribute("datetime", observed);
    expect(stamp?.parentElement).toHaveTextContent(`${expected} · ${stamp?.textContent}`);
  } else {
    expect(screen.getByText(expected)).toBeVisible();
    expect(container.querySelector("time")).toBeNull();
  }
});
