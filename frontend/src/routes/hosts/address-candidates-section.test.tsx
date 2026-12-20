import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostAddressCandidates } from "../../api/hooks/use-host-address-candidates";
import { renderWithRouter } from "../../test/utils";
import { AddressCandidatesSection } from "./address-candidates-section";

vi.mock("../../api/hooks/use-host-address-candidates", () => ({
  useHostAddressCandidates: vi.fn(),
}));
const mockCandidates = vi.mocked(useHostAddressCandidates);

const first = {
  observation_kind: "scan",
  run_id: "run-1",
  observer_kind: "server",
  observer_id: "server-id-123",
  observer_name: "Scanorama server",
  observed_at: "2026-01-01T01:00:00Z",
};
const latest = {
  observation_kind: "discovery",
  run_id: "run-2",
  observer_kind: "agent",
  observer_id: "agent-id-456",
  observer_name: "lab-agent",
  observed_at: "2026-03-01T02:30:00Z",
};
const candidate = {
  id: "cand-1",
  ip_address: "192.0.2.10",
  incumbent_mac: "02:00:00:00:00:01",
  candidate_mac: "02:00:00:00:00:02",
  incumbent_device_id: "device-uuid-1",
  incumbent_changed: false,
  report_count: 4,
  first_report: first,
  latest_report: latest,
};

function result(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
    data: { data: [candidate], pagination: { total_pages: 1 } },
    ...overrides,
  } as unknown as ReturnType<typeof useHostAddressCandidates>;
}

const region = () => screen.getByRole("region", { name: "Conflicting MAC reports" });

describe("AddressCandidatesSection", () => {
  beforeEach(() => {
    mockCandidates.mockReset().mockReturnValue(result());
  });

  it("shows both MACs, the report count and the first and latest observers", async () => {
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(mockCandidates).toHaveBeenLastCalledWith("a", 1);
    const section = within(region());
    expect(section.getByText(/held separately/)).toBeInTheDocument();
    expect(section.getByText(/does not prove that another device took over/)).toBeInTheDocument();
    const row = within(section.getByRole("listitem"));
    expect(row.getByText("192.0.2.10")).toBeInTheDocument();
    expect(row.getByText("Stored MAC at the time").nextElementSibling).toHaveTextContent("02:00:00:00:00:01");
    expect(row.getByText("Reported MAC").nextElementSibling).toHaveTextContent("02:00:00:00:00:02");
    expect(row.getByText("Reports").nextElementSibling).toHaveTextContent("4");
    const firstLine = row.getByText("First report").nextElementSibling as HTMLElement;
    expect(firstLine).toHaveTextContent("Scanorama server");
    expect(firstLine).toHaveTextContent("scan");
    expect(firstLine.querySelector("time")).toHaveAttribute("datetime", first.observed_at);
    expect(firstLine.querySelector("time")).toHaveTextContent(new Date(first.observed_at).toLocaleString());
    const latestLine = row.getByText("Latest report").nextElementSibling as HTMLElement;
    expect(latestLine).toHaveTextContent("lab-agent (agent)");
    expect(latestLine).toHaveTextContent("discovery");
    expect(latestLine.querySelector("time")).toHaveAttribute("datetime", latest.observed_at);
    expect(row.queryByText(/has changed since this comparison/)).not.toBeInTheDocument();
  });

  it("is read-only and exposes no raw IDs", async () => {
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    const section = region();
    expect(within(section).queryByRole("link")).not.toBeInTheDocument();
    expect(within(section).queryByRole("button")).not.toBeInTheDocument();
    for (const id of ["cand-1", "device-uuid-1", "run-1", "run-2", "server-id-123", "agent-id-456"]) {
      expect(section.innerHTML).not.toContain(id);
    }
  });

  it("shows a single report once", async () => {
    mockCandidates.mockReturnValue(result({
      data: {
        data: [{ ...candidate, report_count: 1, first_report: first, latest_report: first }],
        pagination: { total_pages: 1 },
      },
    }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    const row = within(screen.getByRole("listitem"));
    expect(row.getByText("Reported by").nextElementSibling).toHaveTextContent("Scanorama server");
    expect(row.queryByText("First report")).not.toBeInTheDocument();
    expect(row.queryByText("Latest report")).not.toBeInTheDocument();
    expect(row.getAllByText("Scanorama server")).toHaveLength(1);
  });

  it("warns when the address's MAC or device link changed since the report", async () => {
    mockCandidates.mockReturnValue(result({
      data: { data: [{ ...candidate, incumbent_changed: true }], pagination: { total_pages: 1 } },
    }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.getByText(/MAC or device link has changed since this comparison/)).toBeInTheDocument();
  });

  it("renders nothing when the first page is empty", async () => {
    mockCandidates.mockReturnValue(result({ data: { data: [], pagination: { total_pages: 0 } } }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.queryByRole("region", { name: "Conflicting MAC reports" })).not.toBeInTheDocument();
  });

  it("shows a skeleton while loading", async () => {
    mockCandidates.mockReturnValue(result({ isLoading: true, data: undefined }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(region().querySelector(".animate-pulse")).toBeInTheDocument();
  });

  it("reports an error and retries", async () => {
    const refetch = vi.fn();
    mockCandidates.mockReturnValue(result({ isError: true, data: undefined, refetch }));
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(within(region()).getByRole("alert")).toHaveTextContent("Could not load conflicting MAC reports.");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalled();
  });

  it("pages through candidates and returns to page one if the results shrink", async () => {
    mockCandidates.mockImplementation((_host, page) =>
      result({
        data: page === 1
          ? { data: [candidate], pagination: { total_pages: 2 } }
          : { data: [], pagination: { total_pages: 1 } },
      }),
    );
    await renderWithRouter(<AddressCandidatesSection hostId="a" />);
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockCandidates).toHaveBeenLastCalledWith("a", 2);
    expect(screen.getByText(/This page has no reports/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Return to first page" }));
    expect(mockCandidates).toHaveBeenLastCalledWith("a", 1);
    expect(screen.getByRole("listitem")).toHaveTextContent("192.0.2.10");
  });
});
