import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { InterfacesSection } from "./snmp-section";

type Host = Parameters<typeof InterfacesSection>[0]["host"];

describe("InterfacesSection", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("shows the name and MAC of each interface", () => {
    const host = {
      snmp_data: {
        if_count: 2,
        interfaces: [
          { name: "lo", status: "up" },
          { name: "eth0", status: "down", mac: "02:00:5e:10:00:01" },
        ],
      },
    } as Host;

    render(<InterfacesSection host={host} />);

    expect(screen.getByText("lo")).toBeInTheDocument();
    expect(screen.getByText("eth0")).toBeInTheDocument();
    expect(screen.getByText("02:00:5e:10:00:01")).toBeInTheDocument();
  });

  it("scrolls sideways instead of breaking inside words", () => {
    const host = { snmp_data: { interfaces: [{ name: "eth0", status: "up" }] } } as Host;

    render(<InterfacesSection host={host} />);

    expect(screen.getByRole("table")).toHaveClass("whitespace-nowrap");
    expect(screen.getByRole("table").parentElement).toHaveClass("overflow-x-auto");
  });

  it("does not number an interface without a name", () => {
    const host = { snmp_data: { interfaces: [{ status: "up" }] } } as Host;

    render(<InterfacesSection host={host} />);

    expect(screen.getByText("unnamed")).toBeInTheDocument();
    expect(screen.queryByText("if1")).not.toBeInTheDocument();
  });

  it("lists interfaces that share a name without a React key warning", () => {
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    const host = {
      snmp_data: {
        interfaces: [
          { name: "Ethernet Interface", status: "up" },
          { name: "Ethernet Interface", status: "down" },
        ],
      },
    } as Host;

    render(<InterfacesSection host={host} />);

    expect(screen.getAllByText("Ethernet Interface")).toHaveLength(2);
    expect(consoleError).not.toHaveBeenCalled();
  });
});
