import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostCoverage, useHostCoverageDetails } from "../../api/hooks/use-host-coverage";
import type { FilterGroup } from "../../lib/filter-expr";
import { identityCase } from "../../test/identity";
import { CoverageMatrix } from "./coverage-matrix";
import type { HostResponse } from "./types";

vi.mock("../../api/hooks/use-host-coverage", () => ({
  useHostCoverage: vi.fn(),
  useHostCoverageDetails: vi.fn(),
}));
vi.mock("../../components/toast-provider", () => ({ useToast: () => ({ toast: { error: vi.fn() } }) }));
const mockCoverage = vi.mocked(useHostCoverage);
const mockDetails = vi.mocked(useHostCoverageDetails);

const coverage = {
  data: {
    total: 58, os_general: 30, os_undetermined: 5,
    missing: { name: 24, os: 9, device_type: 30, mac: 0, ports: 4, services: 10 },
    with_open_ports: 40,
  },
} as unknown as ReturnType<typeof useHostCoverage>;

const details = (hosts: unknown[] | undefined, isError = false) =>
  ({ data: hosts && { hosts }, isError }) as unknown as ReturnType<typeof useHostCoverageDetails>;

const recent = new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString();

/** A host with everything known. */
const full: HostResponse = {
  id: "a",
  ip_address: "192.0.2.1",
  display_name: "nas",
  display_name_source: "mdns",
  mac_address: "02:00:00:00:00:01",
  vendor: "Acme",
  identity: identityCase("os-family-without-a-name"),
  os_confidence: 95,
  device_type: "nas",
  device_type_source: "inferred",
  device_type_confidence: 90,
  last_port_scan_at: recent,
  last_port_scan_ports: 1000,
  knowledge_score: 90,
};
const bare: HostResponse = {
  id: "b",
  os_applicability: "general",
  ip_address: "192.0.2.2",
  display_name: "192.0.2.2",
  display_name_source: "ip",
};
const unsure: HostResponse = {
  ...full,
  id: "c",
  ip_address: "192.0.2.3",
  os_confidence: 40,
  device_type_confidence: 30,
  last_port_scan_at: "2020-01-01T00:00:00Z",
  last_port_scan_ports: undefined,
};

function renderMatrix(overrides: Partial<Parameters<typeof CoverageMatrix>[0]> = {}) {
  const props = {
    hosts: [full, bare, unsure],
    isLoading: false,
    isError: false,
    filters: {},
    activeFilter: null as FilterGroup | null,
    enabled: true,
    onFilter: vi.fn(),
    sortBy: "last_seen" as const,
    sortOrder: "desc" as const,
    onSort: vi.fn(),
    canSelect: true,
    selectedIds: new Set<string>(),
    pageSelected: false,
    onToggleAll: vi.fn(),
    onToggle: vi.fn(),
    isFocused: () => false,
    rowProps: (i: number) => ({ id: `row-${i}`, "aria-current": undefined }),
    onOpen: vi.fn(),
    ...overrides,
  };
  render(<CoverageMatrix {...props} />);
  return props;
}

const cells = (ip: string) =>
  within(screen.getByRole("row", { name: new RegExp(ip.replaceAll(".", "\\.")) }))
    .getAllByRole("cell")
    .slice(2)
    .map((c) => c.textContent);

beforeEach(() => {
  mockCoverage.mockReset().mockReturnValue(coverage);
  mockDetails.mockReset().mockReturnValue(
    details([
      { host_id: "a", open_ports: 3, identified_ports: 3, guessed_ports: 0, certificates: 2 },
      { host_id: "b", open_ports: 0, certificates: 0 },
      { host_id: "c", open_ports: 3, identified_ports: 1, guessed_ports: 2, certificates: 1 },
    ]),
  );
});

describe("CoverageMatrix", () => {
  it("asks for the details of the hosts shown", () => {
    renderMatrix();
    expect(mockDetails).toHaveBeenCalledWith(["a", "b", "c"]);
  });

  it("writes out whether each value is known, guessed or missing", () => {
    renderMatrix();
    expect(cells("192.0.2.1")).toEqual([
      "nas", "02:00:00:00:00:01Acme", "Linux", "NAS", "1,000 ports · 3h ago", "3 of 3", "2 certificates", "90",
    ]);
    expect(cells("192.0.2.2")).toEqual([
      "Missing", "Missing", "Missing", "Missing", "Never", "Not scanned", "None seen", "—",
    ]);
    const doubtful = cells("192.0.2.3");
    expect(doubtful[2]).toBe("Linux");
    expect(doubtful[3]).toBe("NAS guess");
    expect(doubtful[4]).toMatch(/ stale$/);
    expect(doubtful[5]).toBe("1 of 3 guess");
    expect(doubtful[6]).toBe("1 certificate");
  });

  it("counts a named firmware platform as known", () => {
    renderMatrix({ hosts: [{ ...bare, identity: identityCase("known-os-without-family") }] });
    expect(cells("192.0.2.2")[2]).toContain("DSM");
    expect(cells("192.0.2.2")[2]).not.toContain("Missing");
  });

  it("marks open ports without any name as missing", () => {
    mockDetails.mockReturnValue(details([{ host_id: "a", open_ports: 3, identified_ports: 1, guessed_ports: 1 }]));
    renderMatrix({ hosts: [full] });
    expect(screen.getByText("1 of 3")).toHaveClass("border-dashed");
  });

  it("shows coverage in the headers and filters to the hosts missing a value", async () => {
    const props = renderMatrix();
    expect(screen.getByRole("button", { name: /^OS: known for 21 of 30/ })).toHaveTextContent("21/30");
    expect(screen.getByRole("button", { name: /^Services: known for 30 of 40/ })).toHaveTextContent("30/40");
    expect(screen.getByRole("button", { name: /^MAC address: known for 58 of 58/ })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: /^Ports scanned: known for 54 of 58/ }));
    expect(props.onFilter).toHaveBeenCalledWith({
      op: "AND",
      conditions: [{ field: "missing", cmp: "is", value: "ports" }],
    });
  });

  it("sorts by score and by last port scan", async () => {
    const props = renderMatrix({ sortBy: "knowledge_score" });
    expect(screen.getByRole("columnheader", { name: "Score" })).toHaveAttribute("aria-sort", "descending");
    await userEvent.click(screen.getByRole("button", { name: "Ports scanned" }));
    expect(props.onSort).toHaveBeenCalledWith("last_port_scan");
  });

  it("opens a host from its row, but not from its checkbox", async () => {
    const props = renderMatrix();
    await userEvent.click(screen.getByRole("checkbox", { name: "Select 192.0.2.1" }));
    expect(props.onToggle).toHaveBeenCalledWith("a", true);
    expect(props.onOpen).not.toHaveBeenCalled();
    await userEvent.click(screen.getByText("Not scanned"));
    expect(props.onOpen).toHaveBeenCalledWith(bare, 1);
  });

  it("shows loading, empty and failed states", () => {
    mockDetails.mockReturnValue(details(undefined));
    renderMatrix({ hosts: [full] });
    expect(document.querySelectorAll(".animate-pulse")).toHaveLength(2);

    mockDetails.mockReturnValue(details(undefined, true));
    renderMatrix({ hosts: [full] });
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load services and certificates.");

    renderMatrix({ hosts: [] });
    expect(screen.getByText("No hosts found.")).toBeInTheDocument();
    renderMatrix({ isError: true });
    expect(screen.getByText("Failed to load hosts.")).toBeInTheDocument();
  });
});
