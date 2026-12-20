import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostObservations } from "../../api/hooks/use-host-observations";
import { renderWithRouter } from "../../test/utils";
import { ObservationsSection } from "./observations-section";

vi.mock("../../api/hooks/use-host-observations", () => ({
  useHostObservations: vi.fn(),
}));

const mockHistory = vi.mocked(useHostObservations);
const discovery = {
  observer_name: "Branch office",
  observer_kind: "agent",
  observer_id: "branch-id",
  observed_at: "2026-01-01T01:00:00Z",
  recorded_at: "2026-01-01T20:00:00Z",
  observed_ip: "192.0.2.10",
  device_id_at_observation: "01234567-89ab-cdef-0123-456789abcdef",
  observation_kind: "discovery",
  run_id: "discovery-1",
  run_available: true,
};
const scan = {
  ...discovery,
  observer_name: "Central",
  observer_kind: "server",
  observer_id: "server-id",
  observed_at: "2026-01-01T16:00:00Z",
  device_id_at_observation: undefined,
  observation_kind: "scan",
  run_id: "scan-1",
};
function historyResult(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    data: {
      first_discovered_by: discovery,
      last_observed_by: scan,
      data: [scan, discovery],
      pagination: { total_pages: 1 },
    },
    ...overrides,
  } as unknown as ReturnType<typeof useHostObservations>;
}

describe("ObservationsSection", () => {
  beforeEach(() => {
    mockHistory.mockReset().mockReturnValue(historyResult());
  });

  it("shows each observer and links the corresponding available run", async () => {
    await renderWithRouter(<ObservationsSection hostId="a" />);
    const [latest, first] = screen.getAllByRole("listitem");
    expect(latest).toHaveTextContent("Central (server)");
    expect(latest).not.toHaveTextContent("Device at the time");
    expect(within(latest).getByRole("link", { name: "Scan" })).toHaveAttribute(
      "href",
      "/scans?scan=scan-1",
    );
    expect(first).toHaveTextContent("Branch office (agent)");
    expect(first).toHaveTextContent("192.0.2.10");
    expect(
      within(first).getByTitle(discovery.device_id_at_observation),
    ).toHaveTextContent("Device at the time 01234567");
    expect(first.querySelector("time")).toHaveAttribute(
      "datetime",
      discovery.observed_at,
    );
    expect(
      within(first).getByRole("link", { name: "Discovery" }),
    ).toHaveAttribute("href", "/discovery?job=discovery-1");
  });

  it("leaves pruned jobs and enrichment unlinked and preserves unknown origin", async () => {
    mockHistory.mockReturnValue(
      historyResult({
        data: {
          first_discovered_by: null,
          last_observed_by: { ...scan, run_available: false },
          data: [
            { ...scan, run_available: false },
            { ...discovery, run_available: false },
            { ...scan, observation_kind: "enrichment", run_available: false },
          ],
        },
      }),
    );
    await renderWithRouter(<ObservationsSection hostId="a" />);
    expect(screen.getByText("Unknown")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText(/enrichment/i)).toBeInTheDocument();
    expect(screen.getAllByTitle("Run unavailable")).toHaveLength(3);
    expect(
      screen.queryByRole("button", { name: "Next page" }),
    ).not.toBeInTheDocument();
  });

  it("uses the full-history summaries on both pages", async () => {
    mockHistory.mockImplementation((_id, page) =>
      historyResult({
        data: {
          first_discovered_by: discovery,
          last_observed_by: scan,
          data: page === 1 ? [scan] : [discovery],
          pagination: { total_pages: 2 },
        },
      }),
    );
    await renderWithRouter(<ObservationsSection hostId="a" />);
    const previous = screen.getByRole("button", { name: "Previous page" });
    const next = screen.getByRole("button", { name: "Next page" });
    expect(previous).toBeDisabled();
    expect(screen.getByText("Branch office")).toBeInTheDocument();
    await userEvent.click(next);
    expect(mockHistory).toHaveBeenLastCalledWith("a", 2);
    expect(screen.getByText("Central")).toBeInTheDocument();
    expect(screen.getByRole("listitem")).toHaveTextContent("Branch office");
    expect(screen.getByRole("link", { name: "Scan" })).toHaveAttribute(
      "href",
      "/scans?scan=scan-1",
    );
    expect(
      document.querySelector(`time[datetime="${scan.observed_at}"]`),
    ).toBeInTheDocument();
    expect(next).toBeDisabled();
    await userEvent.click(previous);
    expect(mockHistory).toHaveBeenLastCalledWith("a", 1);
    expect(screen.getByRole("listitem")).toHaveTextContent("Central");
  });

  it("keeps the server label concise and distinguishes sightings from other updates", async () => {
    const server = { ...scan, observer_name: "Scanorama server" };
    mockHistory.mockReturnValue(
      historyResult({
        data: {
          first_discovered_by: null,
          last_observed_by: server,
          data: [server],
        },
      }),
    );
    await renderWithRouter(<ObservationsSection hostId="a" />);
    expect(screen.getByRole("listitem")).toHaveTextContent("Scanorama server");
    expect(screen.getByRole("listitem")).not.toHaveTextContent("(server)");
    expect(screen.getByText(/Only confirmed sightings/)).toBeInTheDocument();
  });

  it("shows the MAC each observation reported alongside its original IP", async () => {
    mockHistory.mockReturnValue(
      historyResult({
        data: {
          first_discovered_by: {
            ...discovery,
            observed_mac: "AA:BB:CC:00:00:01",
          },
          last_observed_by: { ...scan, observed_mac: "AA:BB:CC:00:00:02" },
          data: [
            {
              ...scan,
              observed_ip: "192.0.2.20",
              observed_mac: "AA:BB:CC:00:00:02",
            },
            { ...discovery, observed_mac: "AA:BB:CC:00:00:01" },
          ],
        },
      }),
    );
    await renderWithRouter(<ObservationsSection hostId="a" />);
    const [latest, first] = screen.getAllByRole("listitem");
    expect(latest).toHaveTextContent(
      "192.0.2.20 · Reported MAC AA:BB:CC:00:00:02",
    );
    expect(latest).not.toHaveTextContent("AA:BB:CC:00:00:01");
    expect(first).toHaveTextContent(
      "192.0.2.10 · Reported MAC AA:BB:CC:00:00:01",
    );
    expect(first).not.toHaveTextContent("AA:BB:CC:00:00:02");
    expect(
      within(first).getByTitle("MAC address reported by this observation"),
    ).toHaveTextContent("AA:BB:CC:00:00:01");
  });

  it("does not invent a MAC for observations recorded without one", async () => {
    mockHistory.mockReturnValue(
      historyResult({
        data: {
          first_discovered_by: discovery,
          last_observed_by: { ...scan, observed_mac: null },
          data: [
            { ...scan, observed_mac: null },
            { ...discovery, observed_mac: "" },
            { ...discovery, run_id: "discovery-2" },
          ],
        },
      }),
    );
    await renderWithRouter(<ObservationsSection hostId="a" />);
    const rows = screen.getAllByRole("listitem");
    expect(rows).toHaveLength(3);
    for (const row of rows) {
      expect(row).not.toHaveTextContent(/MAC/);
      expect(row).toHaveTextContent("192.0.2.10");
    }
    expect(screen.queryByText(/no mac|none|n\/a/i)).not.toBeInTheDocument();
  });

  it("shows a skeleton while loading", async () => {
    mockHistory.mockReturnValue(
      historyResult({ isLoading: true, data: undefined }),
    );
    const { container } = await renderWithRouter(
      <ObservationsSection hostId="a" />,
    );
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByText("Unknown")).not.toBeInTheDocument();
  });

  it("distinguishes errors from missing history", async () => {
    mockHistory.mockReturnValue(
      historyResult({ isError: true, data: undefined }),
    );
    await renderWithRouter(<ObservationsSection hostId="a" />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not load observation history.",
    );
    expect(screen.queryByText("Unknown")).not.toBeInTheDocument();
  });
});
