import { describe, it, expect, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { HostSmartScanPreviewModal } from "./smart-scan-preview-modal";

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
