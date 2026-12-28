import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import { MDNSServices } from "./mdns-services";

it("shows service claims separately without repeating the host model", () => {
  const host = {
    mdns_model: "Receiver",
    mdns_services: [
      { type: "_airplay._tcp", port: 7000, model: "Receiver" },
      { type: "_googlecast._tcp", port: 8009, model: "Receiver Plus" },
    ],
  };
  const { rerender } = render(<MDNSServices host={host} />);
  expect(screen.getByText("_airplay._tcp:7000")).toBeInTheDocument();
  expect(screen.queryByText("· Receiver")).toBeNull();
  expect(screen.getByText("· Receiver Plus")).toBeInTheDocument();
  rerender(<MDNSServices host={{}} />);
  expect(screen.queryByText("mDNS services")).toBeNull();
});
