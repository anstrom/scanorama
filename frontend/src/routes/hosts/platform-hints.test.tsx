import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { PlatformHints } from "./platform-hints";

it("explains shared endpoint evidence without declaring a node", () => {
  const hint = { name: "Talos Linux", evidence: ["TLS SAN talos.default"], shared_address: true };
  const { rerender } = render(<PlatformHints host={{ platform_hints: [hint] }} />);
  expect(screen.getByText("TLS SAN talos.default")).toBeInTheDocument();
  expect(screen.getByText(/shares a MAC/)).toBeInTheDocument();
  rerender(<PlatformHints host={{}} />);
  expect(screen.queryByText("Possible platforms")).toBeNull();
});
