import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { hostsFilter } from "../lib/filter-expr";
import { renderWithRouter } from "../test/utils";
import { BatchSmartScanPreviewModal, HostSmartScanPreviewModal } from "./smart-scan-preview-modal";

describe("HostSmartScanPreviewModal", () => {
  it("labels the device identification stage", () => {
    render(
      <HostSmartScanPreviewModal
        hostIp="192.168.0.156"
        stage={{
          stage: "device_identification",
          scan_type: "syn",
          ports: "T:7000,7100",
          os_detection: false,
          reason: "device type unknown or uncertain — probing identifying ports",
        }}
        isPending={false}
        onConfirm={vi.fn()}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByText("Device Identification")).toBeInTheDocument();
    expect(screen.getByText(/probing identifying ports/)).toBeInTheDocument();
  });

  it("keeps the full port list and both actions reachable by keyboard", async () => {
    const user = userEvent.setup();
    const ports = `T:${Array.from({ length: 250 }, (_, i) => 10000 + i).join(",")},U:53,161`;
    const onConfirm = vi.fn();
    const onClose = vi.fn();
    render(
      <HostSmartScanPreviewModal
        hostIp="192.0.2.10"
        stage={{ stage: "port_expansion", scan_type: "syn", ports }}
        isPending={false}
        onConfirm={onConfirm}
        onClose={onClose}
      />,
    );

    const details = screen.getByRole("region", { name: "Scan details" });
    expect(within(details).getByText("Ports")).toBeInTheDocument();
    expect(within(details).getByText(ports)).toBeInTheDocument();

    await user.tab();
    expect(screen.getByRole("button", { name: "Close" })).toHaveFocus();
    await user.tab();
    expect(details).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("button", { name: "Cancel" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("button", { name: "Run Smart Scan" })).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(onConfirm).toHaveBeenCalledTimes(1);
    await user.tab({ shift: true });
    await user.keyboard("{Enter}");
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("BatchSmartScanPreviewModal keyboard", () => {
  it("takes focus and closes on Escape", () => {
    const onClose = vi.fn();
    render(
      <BatchSmartScanPreviewModal
        networkName="Office"
        summary={{}}
        isPending={false}
        onConfirm={vi.fn()}
        onClose={onClose}
      />,
    );
    const dialog = screen.getByRole("dialog", { name: "Smart Scan batch preview" });
    expect(dialog).toHaveFocus();
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("BatchSmartScanPreviewModal groups", () => {
  it("links each count to the hosts of the group in the network", async () => {
    const onClose = vi.fn();
    await renderWithRouter(
      <BatchSmartScanPreviewModal
        networkName="Office"
        networkCidr="192.168.1.0/24"
        summary={{ no_os_info: { count: 4 }, no_ports: { count: 0 }, stale: { count: 1 } }}
        isPending={false}
        onConfirm={vi.fn()}
        onClose={onClose}
      />,
    );

    for (const [name, gap] of [["OS detection due: show 4 hosts", "no_os_info"], ["Stale (>30 days): show 1 host", "stale"]]) {
      const link = screen.getByRole("link", { name });
      const url = new URL(link.getAttribute("href")!, "http://test");
      expect(url.pathname).toBe("/hosts");
      expect(url.searchParams.get("net")).toBe("192.168.1.0/24");
      expect(url.searchParams.get("filter")).toBe(hostsFilter({ field: "smart_gap", cmp: "is", value: gap! }));
    }
    expect(screen.queryByRole("link", { name: /Needs port scan/ })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("link", { name: /OS detection due/ }));
    expect(onClose).toHaveBeenCalled();
  });
});
