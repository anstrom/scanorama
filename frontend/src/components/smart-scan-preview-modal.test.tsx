import { describe, it, expect, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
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
