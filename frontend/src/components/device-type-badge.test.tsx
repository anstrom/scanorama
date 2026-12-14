import { render, screen } from "@testing-library/react";
import { describe, it, expect } from "vitest";
import { DeviceTypeBadge } from "./device-type-badge";

describe("DeviceTypeBadge", () => {
  it("renders the label and an icon", () => {
    const { container } = render(<DeviceTypeBadge type="printer" source="inferred" confidence={85} />);
    expect(screen.getByText("Printer")).toBeInTheDocument();
    expect(container.querySelector("svg")).not.toBeNull();
  });

  it("explains the source in the tooltip", () => {
    render(<DeviceTypeBadge type="nas" source="inferred" confidence={85} />);
    expect(screen.getByTitle("NAS · Detected automatically (85% confidence)")).toBeInTheDocument();
  });

  it("marks manual types", () => {
    render(<DeviceTypeBadge type="camera" source="manual" />);
    expect(screen.getByText(/manual/)).toBeInTheDocument();
    expect(screen.getByTitle("Camera · Set manually")).toBeInTheDocument();
  });

  it("falls back to Unknown for missing or unrecognised types", () => {
    const { rerender } = render(<DeviceTypeBadge />);
    expect(screen.getByText("Unknown")).toBeInTheDocument();
    rerender(<DeviceTypeBadge type="toaster" />);
    expect(screen.getByText("Unknown")).toBeInTheDocument();
    expect(screen.queryByText(/manual/)).not.toBeInTheDocument();
  });
});
