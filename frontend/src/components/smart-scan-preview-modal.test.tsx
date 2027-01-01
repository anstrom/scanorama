import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { hostsFilter } from "../lib/filter-expr";
import { renderWithRouter } from "../test/utils";
import { BatchSmartScanPreviewModal } from "./smart-scan-preview-modal";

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
