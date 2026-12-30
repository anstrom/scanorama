import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { HostnameCell } from "./hostname-cell";
import type { HostResponse } from "./types";

const mockToastSuccess = vi.fn();
vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: mockToastSuccess, error: vi.fn() } }),
}));

const mockUpdateHost = vi.fn();
vi.mock("../../api/hooks/use-hosts", () => ({
  useUpdateHost: () => ({ mutateAsync: mockUpdateHost, isPending: false }),
}));

function host(fields: Partial<HostResponse>) {
  return { id: "host-1", ip_address: "192.0.2.60", ...fields } as HostResponse;
}

describe("HostnameCell", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockUpdateHost.mockResolvedValue({});
  });

  it("has no disclosure without other names", () => {
    render(<HostnameCell host={host({ display_name: "Desk" })} editable={false} />);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("expands read-only names by keyboard and stays open across refreshes", async () => {
    const row = host({
      display_name: "Desk",
      other_names: [
        { name: "desk.example.test", sources: ["cert", "dns_zone"] },
        { name: "office.example.test", sources: ["ptr"] },
      ],
    });
    const { rerender } = render(<HostnameCell host={row} editable={false} />);
    const toggle = screen.getByRole("button", { name: "Show 2 more names" });
    expect(toggle).toHaveTextContent("+2");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await userEvent.tab();
    await userEvent.keyboard("{Enter}");
    rerender(<HostnameCell host={{ ...row }} editable={false} />);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(toggle).toHaveAttribute("aria-controls", screen.getByRole("list").id);
    expect(screen.getByText("desk.example.test")).toHaveTextContent("Cert, DNS Zone");
    expect(screen.getByText("office.example.test")).toHaveTextContent("PTR");
    await userEvent.click(screen.getByRole("button", { name: "Hide 2 more names" }));
    expect(screen.queryByRole("list")).not.toBeInTheDocument();
  });

  it.each(["cert", "dns_zone", "ptr"] as const)("shows the DNS name when it comes from %s", (source) => {
    render(
      <HostnameCell
        host={host({
          hostname: "scanorama",
          display_name: "scanorama.s6.example.com",
          display_name_source: source,
        })}
        editable={false}
      />,
    );
    const name = screen.getByText("scanorama.s6.example.com");
    expect(name).toHaveAttribute("title", "scanorama.s6.example.com\nHostname: scanorama");
    expect(screen.queryByText("scanorama")).not.toBeInTheDocument();
  });

  it.each(["custom", "mdns", "snmp"] as const)("shows the display name when it comes from %s", (source) => {
    render(
      <HostnameCell
        host={host({ hostname: "nas", display_name: "Backup NAS", display_name_source: source })}
        editable={false}
      />,
    );
    expect(screen.getByText("Backup NAS")).toHaveAttribute("title", "Backup NAS\nHostname: nas");
  });

  it("shows a dash when the hostname is not used as a name, with the hostname in the tooltip", () => {
    render(
      <HostnameCell
        host={host({ hostname: "dhcp-60.example.test", display_name: "192.0.2.60" })}
        editable={false}
      />,
    );
    const name = screen.getByText("—");
    expect(name).toHaveClass("italic");
    expect(name).toHaveAttribute("title", "—\nHostname: dhcp-60.example.test");
  });

  it.each(["manual", "hostname"] as const)("shows a hostname that is the display name itself (%s)", (source) => {
    render(
      <HostnameCell host={host({ hostname: "nas", display_name: "nas", display_name_source: source })} editable={false} />,
    );
    expect(screen.getByText("nas")).toHaveAttribute("title", "nas");
  });

  it("shows a hostname of unknown source as the host panel does", () => {
    render(
      <HostnameCell
        host={host({ hostname: "printer.local", display_name: "printer", display_name_source: "hostname" })}
        editable={false}
      />,
    );
    expect(screen.getByText("printer")).toHaveAttribute("title", "printer\nHostname: printer.local");
  });

  it("shows the DNS name when there is no hostname, with a tooltip", () => {
    render(
      <HostnameCell
        host={host({ display_name: "web.example.com", display_name_source: "cert" })}
        editable={false}
      />,
    );
    expect(screen.getByText("web.example.com")).toHaveAttribute("title", "web.example.com");
  });

  it("does not repeat an address even without a source", () => {
    render(<HostnameCell host={host({ display_name: "192.0.2.60" })} editable={false} />);
    expect(screen.getByText("—")).toHaveClass("italic");
  });

  it("shows a dash in the editable cell of a host without a name", () => {
    render(
      <HostnameCell
        host={host({ hostname: "dhcp-60.example.test", display_name: "192.0.2.60" })}
        editable
      />,
    );
    const shown = screen.getByRole("button", { name: "Edit" });
    expect(shown).toHaveTextContent("—");
    expect(shown).toHaveClass("italic");
  });

  it("shows the DNS name when editable and edits the hostname field", async () => {
    render(
      <HostnameCell
        host={host({
          hostname: "scanorama",
          display_name: "scanorama.s6.example.com",
          display_name_source: "cert",
        })}
        editable
      />,
    );
    const shown = screen.getByRole("button", { name: "Edit" });
    expect(shown).toHaveTextContent("scanorama.s6.example.com");
    expect(shown).toHaveAttribute("title", "scanorama.s6.example.com\nHostname: scanorama");

    await userEvent.click(shown);
    // The column shows another name than the one edited, so the editor says which it is.
    const input = screen.getByRole("textbox", { name: "Hostname" });
    expect(screen.getByText("Hostname")).toBeInTheDocument();
    expect(input).toHaveValue("scanorama");
    await userEvent.clear(input);
    await userEvent.type(input, "scanner{Enter}");

    expect(mockUpdateHost).toHaveBeenCalledWith({ hostId: "host-1", body: { hostname: "scanner" } });
    expect(mockToastSuccess).toHaveBeenCalledWith("Hostname updated.");
  });
});
