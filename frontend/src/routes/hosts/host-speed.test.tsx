import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { HostSpeed } from "./host-speed";

const normalTitle = "Average round-trip time";
const highTitle = "Average round-trip time · High latency (> 100 ms)";

describe("HostSpeed", () => {
  it.each([null, undefined])("renders a dash when the time is %s", (ms) => {
    render(<HostSpeed ms={ms} />);
    expect(screen.getByText("—")).toHaveAttribute("title", "No response time recorded");
  });

  it.each([0, 12, 100])("renders %i ms in the normal style", (ms) => {
    render(<HostSpeed ms={ms} />);
    const value = screen.getByText(`${ms} ms`);
    expect(value).toHaveAttribute("title", normalTitle);
    expect(value).toHaveClass("tabular-nums");
    expect(value).not.toHaveClass("text-warning", "font-medium");
  });

  it("highlights latency above 100 ms without a Slow badge", () => {
    render(<HostSpeed ms={101} />);
    const value = screen.getByText("101 ms");
    expect(value).toHaveAttribute("title", highTitle);
    expect(value).toHaveClass("tabular-nums", "text-warning", "font-medium");
    expect(screen.queryByText("Slow")).not.toBeInTheDocument();
  });
});
