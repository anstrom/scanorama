import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDeviceServiceHistory } from "../api/hooks/use-devices";
import { renderWithRouter } from "../test/utils";
import { DeviceServiceHistory } from "./device-service-history";

vi.mock("../api/hooks/use-devices", () => ({
  useDeviceServiceHistory: vi.fn(),
}));

type Query = ReturnType<typeof useDeviceServiceHistory>;
const history = vi.mocked(useDeviceServiceHistory);
const result = (overrides: Partial<Query> = {}) =>
  ({
    data: { data: [] },
    isError: false,
    isLoading: false,
    refetch: vi.fn(),
    ...overrides,
  }) as Query;

const https = {
  host_id: "previous",
  run_id: "s1",
  observed_ip: "192.0.2.10",
  observed_at: "2026-02-01T10:00:00Z",
  observer_name: "Office",
  observer_kind: "agent" as const,
  port: 443,
  protocol: "tcp",
  service_name: "https",
  service_product: "nginx",
  service_version: "1.25.3",
};

async function setup() {
  const user = userEvent.setup();
  const { container } = await renderWithRouter(
    <DeviceServiceHistory id="d1" />,
  );
  const click = (name: string) =>
    user.click(screen.getByRole("button", { name }));
  expect(history).not.toHaveBeenCalled();
  await click("Service history");
  return { click, container };
}

describe("Device service history", () => {
  beforeEach(() => history.mockReset().mockReturnValue(result()));

  it("lists each recorded port with its scan, address and observer", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            https,
            {
              ...https,
              port: 22,
              service_name: "ssh",
              service_product: undefined,
              service_version: "9.6",
            },
            {
              ...https,
              host_id: "second",
              run_id: "s2",
              observed_ip: "192.0.2.75",
              port: 161,
              protocol: undefined,
              service_name: undefined,
              service_product: undefined,
              service_version: undefined,
              observer_kind: "server" as const,
              observer_name: "<b>Scanorama server</b>",
            },
          ],
        },
      }),
    );
    await setup();
    expect(screen.getByText(/Only scans with a recorded link/)).toBeVisible();
    const [web, ssh, bare] = screen.getAllByRole("listitem");
    expect(web).toHaveTextContent("443/tcp https");
    expect(web).toHaveTextContent("nginx 1.25.3");
    expect(web).toHaveTextContent("192.0.2.10 · Scan · Office (agent)");
    expect(web.querySelector("time")).toHaveAttribute(
      "datetime",
      https.observed_at,
    );
    expect(screen.getAllByTitle("s1")).toHaveLength(2);
    expect(ssh).toHaveTextContent("22/tcp ssh");
    expect(ssh).toHaveTextContent("9.6");
    expect(ssh).not.toHaveTextContent("nginx");
    expect(bare).toHaveTextContent("161");
    expect(bare).not.toHaveTextContent("161/");
    expect(bare).toHaveTextContent("192.0.2.75");
    expect(bare).toHaveTextContent("<b>Scanorama server</b> (server)");
    expect(bare.querySelector("b")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.queryByText(/banner/i)).toBeNull();
  });

  it("names the merged device a port was recorded for", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            { ...https, recorded_device_id: "d1" },
            { ...https, port: 22, recorded_device_id: "merged-device-id" },
            { ...https, port: 80 },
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
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("recovers a missing page and starts over when reopened", async () => {
    history.mockImplementation((_, page) =>
      result({
        data: {
          data: page === 1 ? [https] : [],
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
    await click("Service history");
    expect(screen.queryByText("Return to first page")).toBeNull();
    await click("Service history");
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
    await click("Service history");
    await click("Service history");
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not load service history.",
    );
    await click("Retry");
    expect(refetch).toHaveBeenCalledOnce();
    history.mockReturnValue(result());
    await click("Service history");
    await click("Service history");
    expect(
      screen.getByText("No open ports recorded for this device."),
    ).toBeInTheDocument();
  });
});
