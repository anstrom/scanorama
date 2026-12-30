import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostCoverage } from "../../api/hooks/use-host-coverage";
import type { FilterGroup } from "../../lib/filter-expr";
import { CoveragePanel } from "./coverage-panel";

vi.mock("../../api/hooks/use-host-coverage", () => ({ useHostCoverage: vi.fn() }));
vi.mock("../../components/toast-provider", () => ({ useToast: () => ({ toast: { error: vi.fn() } }) }));
const mockCoverage = vi.mocked(useHostCoverage);

const result = (overrides = {}) =>
  ({ data: undefined, isError: false, ...overrides }) as unknown as ReturnType<typeof useHostCoverage>;
const counts = (total: number, missing = {}, bands = {}) =>
  result({
    data: {
      total, os_general: 30, os_undetermined: 5,
      missing: { name: 24, os: 9, device_type: 30, mac: 0, ...missing },
      knowledge_score: { "0_25": 8, "25_50": 12, "50_75": 60, "75_100": 40, ...bands },
    },
  });

function renderPanel(activeFilter: FilterGroup | null = null) {
  const onFilter = vi.fn();
  render(
    <CoveragePanel
      filters={{ status: "up", ...(activeFilter ? { filter: JSON.stringify(activeFilter) } : {}) }}
      activeFilter={activeFilter}
      enabled
      onFilter={onFilter}
    />,
  );
  return onFilter;
}

beforeEach(() => {
  mockCoverage.mockReset().mockReturnValue(counts(120));
});

describe("CoveragePanel", () => {
  it("shows the count for each kind of data and score band", () => {
    renderPanel();
    expect(screen.getByText(/OS applicability is undetermined for 5 hosts/)).toBeVisible();
    for (const name of [
      "Missing Name: 24 of 120 hosts",
      "Missing OS: 9 of 30 hosts",
      "Missing Device type: 30 of 120 hosts",
      "Knowledge score 0–24: 8 of 120 hosts",
      "Knowledge score 75–100: 40 of 120 hosts",
    ]) {
      expect(screen.getByRole("button", { name })).toBeEnabled();
    }
    expect(screen.getByRole("button", { name: "Missing MAC address: 0 of 120 hosts" })).toBeDisabled();
  });

  it("counts the gaps in scans and services, and filters to them", async () => {
    mockCoverage.mockReturnValue(result({
      data: { total: 120, missing: { ports: 5, services: 11 }, not_port_scanned_7d: 17 },
    }));
    const onFilter = renderPanel();
    expect(screen.getByRole("button", { name: "Never port-scanned: 5 of 120 hosts" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Unidentified services: 11 of 120 hosts" })).toBeEnabled();
    await userEvent.click(screen.getByRole("button", { name: "Not port-scanned in 7 days: 17 of 120 hosts" }));
    expect(onFilter).toHaveBeenCalledWith({
      op: "AND",
      conditions: [{ field: "port_scan_age_days", cmp: "gt", value: "7" }],
    });
  });

  it("filters to the hosts behind a count", async () => {
    const onFilter = renderPanel();
    await userEvent.click(screen.getByRole("button", { name: /^Missing Name/ }));
    expect(onFilter).toHaveBeenCalledWith({
      op: "AND",
      conditions: [{ field: "missing", cmp: "is", value: "name" }],
    });
  });

  it("lets a selected filter be cleared when no host is left", async () => {
    mockCoverage.mockReturnValue(counts(0));
    const onFilter = renderPanel({ op: "AND", conditions: [{ field: "missing", cmp: "is", value: "mac" }] });
    const button = screen.getByRole("button", { name: /^Missing MAC/ });
    expect(button).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(button);
    expect(onFilter).toHaveBeenCalledWith(null);
  });

  it("counts the bands without the selected one, so another can be picked", async () => {
    const band = { field: "knowledge_score", cmp: "lt", value: "25" } as const;
    mockCoverage.mockImplementation((filters) =>
      filters.filter ? counts(8, { name: 5 }, { "25_50": 0, "50_75": 0, "75_100": 0 }) : counts(120),
    );
    const onFilter = renderPanel({ op: "AND", conditions: [band] });
    expect(screen.getByRole("button", { name: "Missing Name: 5 of 8 hosts" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Knowledge score 75–100: 40 of 120 hosts" }));
    expect(onFilter).toHaveBeenCalledWith({
      op: "AND",
      conditions: [{ field: "knowledge_score", cmp: "gt", value: "74" }],
    });
  });

  it("shows a skeleton while loading and an error when it fails", () => {
    mockCoverage.mockReturnValue(result());
    renderPanel();
    expect(screen.getByLabelText("Loading host coverage")).toHaveClass("animate-pulse");
    mockCoverage.mockReturnValue(result({ isError: true }));
    renderPanel();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load host coverage.");
  });
});
