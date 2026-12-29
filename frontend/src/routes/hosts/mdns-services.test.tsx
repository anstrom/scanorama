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

it("labels unrecognized types even without a resolved endpoint", () => {
  const host = { unrecognized_mdns_types: ["_lab._udp"] };
  const { rerender } = render(<MDNSServices host={host} />);
  expect(screen.getByText("Unrecognized mDNS types")).toBeInTheDocument();
  expect(screen.getByText("_lab._udp")).toBeInTheDocument();
  expect(screen.queryByText("mDNS services")).toBeNull();
  rerender(<MDNSServices host={{ ...host, mdns_services: [{ type: "_ipp._tcp", port: 631 }] }} />);
  expect(screen.getByText("_ipp._tcp:631")).toBeInTheDocument();
  expect(screen.getByText("_lab._udp")).toBeInTheDocument();
});
