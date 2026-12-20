import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDeviceAssignments } from "../api/hooks/use-devices";
import { renderWithRouter } from "../test/utils";
import { DeviceAddressHistory } from "./device-address-history";

vi.mock("../api/hooks/use-devices", () => ({ useDeviceAssignments: vi.fn() }));

type Query = ReturnType<typeof useDeviceAssignments>;
const history = vi.mocked(useDeviceAssignments);
const result = (overrides: Partial<Query> = {}) =>
  ({
    data: { data: [] },
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
    ...overrides,
  }) as Query;

const recorded = "2026-03-01T12:00:00Z";
const first = "2026-03-02T12:00:00Z";
const last = "2026-03-03T12:00:00Z";
const ended = "2026-03-04T12:00:00Z";

async function openHistory() {
  const user = userEvent.setup();
  const view = await renderWithRouter(<DeviceAddressHistory id="d1" />);
  await user.click(
    screen.getByRole("button", { name: "IP assignment history" }),
  );
  return { user, ...view };
}

describe("IP assignment history", () => {
  beforeEach(() => history.mockReset().mockReturnValue(result()));

  it("links the right records and separates observation times from link dates", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            {
              id: "a",
              host_id: "current",
              host_available: true,
              ip_address: "192.0.2.10",
              linked_at: recorded,
              first_observed_at: first,
              last_observed_at: last,
              networks: [{ id: "n", name: "Lab", cidr: "192.0.2.0/24" }],
            },
            {
              id: "b",
              host_id: "older",
              host_available: true,
              ip_address: "192.0.2.20",
              recorded_at: recorded,
              end_reason: "retired",
              ended_at: ended,
              networks: [],
            },
            {
              id: "c",
              host_id: "gone",
              host_available: false,
              ip_address: "192.0.2.10",
              end_reason: "host_deleted",
              ended_at: ended,
            },
          ],
        },
      }),
    );
    await openHistory();
    const [current, old, gone] = screen.getAllByRole("listitem");
    expect(within(current).getByRole("link")).toHaveAttribute(
      "href",
      "/hosts?hostId=current",
    );
    expect(current).toHaveTextContent("Current");
    expect(current).toHaveTextContent("Lab 192.0.2.0/24");
    expect(
      [...current.querySelectorAll("time")].map((t) => t.dateTime),
    ).toEqual([recorded, first, last]);
    expect(within(old).getByRole("link")).toHaveAttribute(
      "href",
      "/hosts?hostId=older",
    );
    expect(old).toHaveTextContent("Start unknown");
    expect(old).toHaveTextContent("Host retired");
    expect(old).toHaveTextContent(
      "No retained observations for this assignment",
    );
    expect([...old.querySelectorAll("time")].map((t) => t.dateTime)).toEqual([
      recorded,
      ended,
    ]);
    expect(gone).toHaveTextContent("Host deleted");
    expect(within(gone).queryByRole("link")).toBeNull();
  });

  it("keeps automatic link evidence with the original assignment after address reuse", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            {
              id: "new",
              ip_address: "192.0.2.75",
              host_available: true,
              host_id: "now",
            },
            {
              id: "past",
              ip_address: "192.0.2.75",
              ended_at: ended,
              end_reason: "detached",
              automatic_link: {
                reason: "discovery_mac_match",
                prior_assignment_id: "earlier-link",
                observed_mac: "00:11:22:33:44:55",
                observed_network: "192.0.2.0/24",
                observer_kind: "agent",
                observer_id: "hidden-id",
                prior_report: {
                  run_id: "earlier-run",
                  observed_ip: "192.0.2.50",
                  observed_at: first,
                  observer_name: "<b>Office</b>",
                  discovery_method: "arp",
                },
                report: {
                  run_id: "link-run",
                  observed_ip: "192.0.2.75",
                  observed_at: last,
                  observer_name: "Renamed",
                  discovery_method: "ping",
                },
              },
            },
          ],
        },
      }),
    );
    const { user } = await openHistory();
    const [current, past] = screen.getAllByRole("listitem");
    expect(within(current).queryByText(/Linked automatically/)).toBeNull();
    const summary = within(past).getByText("Linked automatically by MAC");
    await user.click(summary);
    const details = summary.closest("details")!;
    expect(details).toHaveAttribute("open");
    expect(details).toHaveTextContent(
      "The same agent reported 00:11:22:33:44:55 at both addresses on 192.0.2.0/24.",
    );
    const [earlier, linking] = details.querySelectorAll("dd");
    expect(earlier).toHaveTextContent("192.0.2.50");
    expect(earlier).toHaveTextContent("<b>Office</b> · ARP");
    expect(earlier.querySelector("time")).toHaveAttribute("datetime", first);
    expect(linking).toHaveTextContent("192.0.2.75");
    expect(linking).toHaveTextContent("Renamed · PING");
    expect(linking.querySelector("time")).toHaveAttribute("datetime", last);
    expect(within(past).queryByRole("link")).toBeNull();
    expect(past).not.toHaveTextContent(
      /hidden-id|earlier-link|earlier-run|link-run/,
    );
    expect(past.querySelector("b")).toBeNull();
    expect(past).toHaveTextContent("No retained observations during the link");
  });

  it("omits the explanation for incomplete evidence", async () => {
    history.mockReturnValue(
      result({
        data: {
          data: [
            { id: "a", automatic_link: { reason: "discovery_mac_match" } },
          ],
        },
      }),
    );
    await openHistory();
    expect(screen.queryByText(/Linked automatically/)).toBeNull();
  });

  it("recovers from an empty later page and resets on collapse", async () => {
    history.mockImplementation((_, page) =>
      result({
        data: {
          data:
            page === 1
              ? [
                  {
                    id: "link",
                    ip_address: "192.0.2.1",
                    end_reason: "detached",
                    ended_at: ended,
                  },
                ]
              : [],
          pagination: { total_pages: 2 },
        },
      }),
    );
    const { user } = await openHistory();
    expect(screen.getByText("Detached")).toBeInTheDocument();
    const click = (name: string) =>
      user.click(screen.getByRole("button", { name }));
    await click("Next page");
    expect(history).toHaveBeenLastCalledWith("d1", 2);
    await click("Return to first page");
    expect(history).toHaveBeenLastCalledWith("d1", 1);
    await click("Next page");
    await click("IP assignment history");
    expect(screen.queryByText("Return to first page")).toBeNull();
    await click("IP assignment history");
    expect(history).toHaveBeenLastCalledWith("d1", 1);
  });

  it("shows loading and retry states", async () => {
    history.mockReturnValue(result({ isLoading: true, data: undefined }));
    const { user, container } = await openHistory();
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    const refetch = vi.fn();
    history.mockReturnValue(
      result({ isError: true, data: undefined, refetch }),
    );
    const toggle = screen.getByRole("button", {
      name: "IP assignment history",
    });
    await user.click(toggle);
    await user.click(toggle);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Could not load IP assignments",
    );
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
  });
});
