import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDeviceObservations } from "../api/hooks/use-devices";
import { renderWithRouter } from "../test/utils";
import { DeviceObservationHistory } from "./device-observation-history";

vi.mock("../api/hooks/use-devices", () => ({ useDeviceObservations: vi.fn() }));

type Query = ReturnType<typeof useDeviceObservations>;
const history = vi.mocked(useDeviceObservations);
const result = (overrides: Partial<Query> = {}) =>
  ({
    data: { data: [] },
    isError: false,
    isLoading: false,
    refetch: vi.fn(),
    ...overrides,
  }) as Query;

const scan = {
  host_id: "previous",
  observed_ip: "192.0.2.10",
  observed_at: "2026-02-01T10:00:00Z",
  run_id: "s1",
  observation_kind: "scan" as const,
  run_available: true,
  observer_name: "Office",
  observer_kind: "agent" as const,
};

async function setup() {
  const user = userEvent.setup();
  const { container } = await renderWithRouter(
    <DeviceObservationHistory id="d1" />,
  );
  const click = (name: string) =>
    user.click(screen.getByRole("button", { name }));
  expect(history).not.toHaveBeenCalled();
  await click("Observation history");
  return { click, container };
}

describe("Device observation history", () => {
  beforeEach(() => history.mockReset().mockReturnValue(result()));

  it("keeps addresses from the same run distinct and links only available jobs", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            { ...scan, observed_mac: "00:11:22:33:44:55" },
            {
              ...scan,
              host_id: "second",
              observed_ip: "192.0.2.75",
              observed_mac: null,
            },
            {
              ...scan,
              run_id: "d1",
              observation_kind: "discovery",
              discovery_method: "ping",
              discovery_response: "arp-response",
              observed_network: "192.0.2.0/24",
              observer_kind: "server",
              observer_name: "<b>Original</b>",
            },
            { ...scan, run_id: "gone", run_available: false },
            {
              ...scan,
              run_id: "e1",
              observation_kind: "enrichment",
              run_available: false,
            },
          ],
        },
      }),
    );
    await setup();
    const [first, second, discovery, old, enrichment] =
      screen.getAllByRole("listitem");
    expect(first).toHaveTextContent("192.0.2.10");
    expect(first).toHaveTextContent("Reported MAC 00:11:22:33:44:55");
    expect(first).toHaveTextContent("Office (agent)");
    expect(first.querySelector("time")).toHaveAttribute(
      "datetime",
      scan.observed_at,
    );
    expect(second).toHaveTextContent("192.0.2.75");
    expect(second).not.toHaveTextContent(/MAC|Network|ARP/);
    for (const row of [first, second]) {
      expect(within(row).getByRole("link")).toHaveAttribute(
        "href",
        "/scans?scan=s1",
      );
    }
    expect(discovery).toHaveTextContent("Network 192.0.2.0/24");
    expect(discovery).toHaveTextContent("Method PING · ARP reply");
    expect(discovery).toHaveTextContent("<b>Original</b> (server)");
    expect(discovery.querySelector("b")).toBeNull();
    expect(within(discovery).getByRole("link")).toHaveAttribute(
      "href",
      "/discovery?job=d1",
    );
    expect(old).toHaveTextContent(/scan/i);
    expect(enrichment).toHaveTextContent(/enrichment/i);
    expect(screen.getAllByRole("link")).toHaveLength(3);
  });

  it("names the merged device a sighting was recorded for", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            { ...scan, device_id_at_observation: "d1" },
            {
              ...scan,
              run_id: "s2",
              device_id_at_observation: "merged-device-id",
            },
            { ...scan, run_id: "s3", device_id_at_observation: null },
          ],
        },
      }),
    );
    await setup();
    const [own, inherited, unrecorded] = screen.getAllByRole("listitem");
    expect(inherited).toHaveTextContent(
      "Recorded for merged device merged-device-id",
    );
    expect(own).not.toHaveTextContent("merged device");
    expect(unrecorded).not.toHaveTextContent("merged device");
    expect(
      within(inherited).queryByRole("link", { name: /merged/ }),
    ).toBeNull();
  });

  it("recovers a missing page and starts over when reopened", async () => {
    history.mockImplementation((_, page) =>
      result({
        data: {
          data: page === 1 ? [scan] : [],
          pagination: { total_pages: 2 },
        },
      }),
    );
    const { click } = await setup();
    await click("Next page");
    expect(history).toHaveBeenLastCalledWith("d1", 2);
    await click("Return to first page");
    expect(history).toHaveBeenLastCalledWith("d1", 1);
    await click("Next page");
    await click("Observation history");
    expect(screen.queryByText("Return to first page")).toBeNull();
    await click("Observation history");
    expect(history).toHaveBeenLastCalledWith("d1", 1);
  });

  it("shows loading, a retryable error and an empty result", async () => {
    history.mockReturnValue(result({ isLoading: true, data: undefined }));
    const { click, container } = await setup();
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    const refetch = vi.fn();
    history.mockReturnValue(
      result({ isError: true, refetch, data: undefined }),
    );
    await click("Observation history");
    await click("Observation history");
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not load device observations.",
    );
    await click("Retry");
    expect(refetch).toHaveBeenCalledOnce();
    history.mockReturnValue(result());
    await click("Observation history");
    await click("Observation history");
    expect(
      screen.getByText("No observations recorded for this device."),
    ).toBeInTheDocument();
  });
});
