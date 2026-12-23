import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { gridValues } from "./grid-values";
import { ScanActivityChart } from "./scan-activity-chart";

const DAYS = [
  { date: "Mon", completed: 4, failed: 0, running: 0 },
  { date: "Tue", completed: 3, failed: 1, running: 0 },
  { date: "Today", completed: 0, failed: 0, running: 2 },
];
const reading = () => screen.getByTestId("scan-activity-reading");
const line = (container: HTMLElement, series: string) =>
  container.querySelector(`[data-series="${series}"]`);

describe("ScanActivityChart", () => {
  it("draws both series on one scale that starts at zero", () => {
    const { container } = render(<ScanActivityChart days={DAYS} />);
    const heights = (series: string) =>
      line(container, series)!.getAttribute("points")!.split(" ").map((p) => Number(p.split(",")[1]));
    expect(heights("completed")).toEqual([0, 25, 100]);
    expect(heights("failed")).toEqual([100, 75, 100]);
  });

  it("leaves out the failed line when nothing failed", () => {
    const { container } = render(<ScanActivityChart days={DAYS.map((d) => ({ ...d, failed: 0 }))} />);
    expect(line(container, "completed")).not.toBeNull();
    expect(line(container, "failed")).toBeNull();
    expect(reading()).toHaveTextContent("Failed 0");
  });

  it("reads the whole period, or the day under the pointer", () => {
    render(<ScanActivityChart days={DAYS} />);
    expect(reading()).toHaveTextContent("7 daysCompleted 7Failed 12 running");
    const tuesday = screen.getByText("Tue: 3 completed, 1 failed").closest("li")!;
    fireEvent.mouseEnter(tuesday);
    expect(reading()).toHaveTextContent("TueCompleted 3Failed 1");
    expect(reading()).not.toHaveTextContent("running");
    fireEvent.mouseLeave(tuesday.closest("ol")!.parentElement!);
    expect(reading()).toHaveTextContent("7 days");
  });

  it("chooses days with the arrow keys", () => {
    render(<ScanActivityChart days={DAYS} />);
    const chart = screen.getByRole("group", { name: /^Scans per day/ });
    fireEvent.keyDown(chart, { key: "ArrowLeft" });
    expect(reading()).toHaveTextContent("TodayCompleted 0");
    fireEvent.keyDown(chart, { key: "ArrowRight" }); // already at the end
    expect(reading()).toHaveTextContent("TodayCompleted 0");
    fireEvent.keyDown(chart, { key: "ArrowLeft" });
    expect(reading()).toHaveTextContent("TueCompleted 3");
    expect(chart.querySelector("[aria-live]")).toHaveTextContent("Tue: 3 completed, 1 failed");
    fireEvent.keyDown(chart, { key: "Escape" });
    expect(reading()).toHaveTextContent("7 days");
  });

  it("leaves the browser's Back and Forward shortcuts alone", () => {
    render(<ScanActivityChart days={DAYS} />);
    const chart = screen.getByRole("group", { name: /^Scans per day/ });
    for (const modifier of ["altKey", "metaKey", "ctrlKey"]) {
      // fireEvent returns false when the handler prevented the default.
      expect(fireEvent.keyDown(chart, { key: "ArrowLeft", [modifier]: true })).toBe(true);
    }
    expect(reading()).toHaveTextContent("7 days");
  });
});

describe("gridValues", () => {
  it.each([
    [1, [1]],
    [3, [1, 2, 3]],
    [4, [2, 4]],
    [21, [10, 20]],
    [70, [50]],
    [1000, [500, 1000]],
  ])("up to %i: %j", (max, want) => {
    expect(gridValues(max)).toEqual(want);
  });
});
