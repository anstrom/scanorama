import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDeviceDecisions } from "../../api/hooks/use-devices";
import { renderWithRouter } from "../../test/utils";
import { DeviceDecisions } from "./device-decisions";

vi.mock("../../api/hooks/use-devices", () => ({
  useDeviceDecisions: vi.fn(),
}));

const mockDecisions = vi.mocked(useDeviceDecisions);
const decision = {
  suggestion_id: "s1",
  action: "merge",
  device_name: "Reception printer",
  device_id: "256be761-6551-4492-9465-93e5f3f09ead",
  decided_at: "2026-01-05T09:45:00Z",
  observed_ip: "192.0.2.15",
  actor_kind: "oidc",
  confidence_reason: "Same MAC",
  confidence_score: 85,
};

function historyResult(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    data: { data: [decision], pagination: { total_pages: 1 } },
    ...overrides,
  } as unknown as ReturnType<typeof useDeviceDecisions>;
}

async function openHistory() {
  const view = await renderWithRouter(<DeviceDecisions hostId="h1" />);
  await userEvent.click(screen.getByRole("button", { name: "Suggestion decision history" }));
  return view;
}

describe("DeviceDecisions", () => {
  beforeEach(() => {
    mockDecisions.mockReset().mockReturnValue(historyResult());
  });

  it("shows the historical name, evidence and reviewer type only on demand", async () => {
    await renderWithRouter(<DeviceDecisions hostId="h1" />);
    const toggle = screen.getByRole("button", { name: "Suggestion decision history" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(mockDecisions).not.toHaveBeenCalled();
    await userEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    expect(mockDecisions).toHaveBeenCalledWith("h1", 1);
    const row = screen.getByRole("listitem");
    expect(row).toHaveTextContent("Merged");
    expect(row).toHaveTextContent("Device at review time Reception printer");
    expect(row).toHaveTextContent("192.0.2.15");
    expect(row).toHaveTextContent("85% match");
    expect(row).toHaveTextContent("Same MAC");
    expect(row).toHaveTextContent("OIDC user");
    expect(screen.getByTitle(decision.device_id)).toHaveTextContent("256be761");
    expect(row.querySelector("time")).toHaveAttribute("datetime", decision.decided_at);
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next page" })).not.toBeInTheDocument();
    await userEvent.click(toggle);
    expect(screen.queryByRole("listitem")).not.toBeInTheDocument();
  });

  it("pages through earlier decisions without losing a zero score", async () => {
    const earlier = {
      ...decision,
      suggestion_id: "s2",
      action: "keep_separate",
      confidence_reason: undefined,
      confidence_score: 0,
      actor_kind: "config_key",
      device_name: "",
    };
    mockDecisions.mockImplementation((_id, page) =>
      historyResult({
        data: { data: page === 1 ? [decision] : [earlier], pagination: { total_pages: 2 } },
      }),
    );
    await openHistory();
    const prev = screen.getByRole("button", { name: "Previous page" });
    const next = screen.getByRole("button", { name: "Next page" });
    expect(prev).toBeDisabled();
    await userEvent.click(next);
    expect(next).toBeDisabled();
    expect(mockDecisions).toHaveBeenLastCalledWith("h1", 2);
    const row = screen.getByRole("listitem");
    expect(row).toHaveTextContent("Kept separate");
    expect(row).toHaveTextContent(decision.device_id);
    expect(row).toHaveTextContent("Config API key");
    expect(row).toHaveTextContent("0% match");
    expect(row).not.toHaveTextContent("Same MAC");
    await userEvent.click(prev);
    expect(mockDecisions).toHaveBeenLastCalledWith("h1", 1);
    expect(screen.getByText("Merged")).toBeInTheDocument();
  });

  it("distinguishes loading from an empty history", async () => {
    mockDecisions.mockReturnValue(historyResult({ data: undefined, isLoading: true }));
    const { container } = await openHistory();
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByText("No device suggestion decisions recorded.")).not.toBeInTheDocument();
  });

  it("offers to retry a failed lookup", async () => {
    const refetch = vi.fn();
    mockDecisions.mockReturnValue(historyResult({ data: undefined, isError: true, refetch }));
    await openHistory();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load device decisions.");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledTimes(1);
  });

  it("shows the empty state without pagination", async () => {
    mockDecisions.mockReturnValue(historyResult({ data: { data: [] } }));
    await openHistory();
    expect(screen.getByText("No device suggestion decisions recorded.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Next page" })).not.toBeInTheDocument();
  });
});
