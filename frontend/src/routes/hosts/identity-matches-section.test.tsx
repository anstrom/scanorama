import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useHostIdentityMatches } from "../../api/hooks/use-host-identity-matches";
import { renderWithRouter } from "../../test/utils";
import { IdentityMatchesSection } from "./identity-matches-section";

vi.mock("../../api/hooks/use-host-identity-matches", () => ({
  useHostIdentityMatches: vi.fn(),
}));

const mockMatches = vi.mocked(useHostIdentityMatches);
const address = {
  host_id: "a3333333-3333-4333-8333-333333333333",
  ip_address: "192.0.2.10",
  hostname: "reception",
  device_id: "device-1",
  device_name: "Office printer",
  first_seen: "2026-01-01T01:00:00Z",
  last_seen: "2026-04-01T02:30:00Z",
  shared: [
    { kind: "name", values: ["printer.local", "printer.example"] },
    { kind: "ssh_key", values: ["SHA256:abc"] },
  ],
  differences: [
    { kind: "mac", values: ["02:00:00:00:01:23"], other_values: ["02:00:00:00:02:34"] },
  ],
};

function matchesResult(overrides = {}) {
  return {
    isLoading: false,
    isError: false,
    data: { data: [address], pagination: { total_pages: 1 } },
    ...overrides,
  } as unknown as ReturnType<typeof useHostIdentityMatches>;
}

describe("IdentityMatchesSection", () => {
  beforeEach(() => {
    mockMatches.mockReset().mockReturnValue(matchesResult());
  });

  it("links the compared address and device, labeling both sides of a difference", async () => {
    await renderWithRouter(<IdentityMatchesSection hostId="a" />);
    expect(screen.getByText(/Different devices can share/)).toBeInTheDocument();
    const row = within(screen.getByRole("listitem"));
    expect(row.getByRole("link", { name: address.ip_address })).toHaveAttribute(
      "href", "/hosts?hostId=" + address.host_id,
    );
    expect(row.getByText("reception")).toBeInTheDocument();
    expect(row.getByRole("link", { name: "Office printer" })).toHaveAttribute(
      "href", "/devices/device-1",
    );
    expect(row.getByText(/First seen/).querySelector("time")).toHaveAttribute("datetime", address.first_seen);
    expect(row.getByText(/Last seen/).querySelector("time")).toHaveAttribute("datetime", address.last_seen);
    expect(row.getByText("Shared name")).toBeInTheDocument();
    expect(row.getByText("printer.local")).toBeInTheDocument();
    expect(row.getByText("printer.example")).toBeInTheDocument();
    expect(row.getByText("Shared SSH key fingerprint")).toBeInTheDocument();
    expect(row.getByText("SHA256:abc")).toBeInTheDocument();
    expect(row.getByText("MAC address differs")).toBeInTheDocument();
    expect(row.getByText("This host").parentElement).toHaveTextContent("02:00:00:00:01:23");
    expect(row.getByText(address.ip_address, { selector: "dt" }).parentElement)
      .toHaveTextContent("02:00:00:00:02:34");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("labels certificate metadata precisely and displays its text without interpreting markup", async () => {
    const text = "CN <img src=x>, issuer Example, 2026-01-01 to 2027-01-01 UTC";
    mockMatches.mockReturnValue(matchesResult({
      data: { data: [{
        host_id: "b",
        ip_address: "192.0.2.20",
        shared: [{ kind: "certificate_metadata", values: [text] }],
        differences: [],
      }] },
    }));
    await renderWithRouter(<IdentityMatchesSection hostId="a" />);
    expect(screen.getByText("Shared certificate metadata")).toBeInTheDocument();
    expect(screen.getByText(text)).toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.queryByText(/differs/)).not.toBeInTheDocument();
    expect(screen.getAllByRole("link")).toHaveLength(1);
  });

  it("pages through related addresses and returns to page one if the results shrink", async () => {
    mockMatches.mockImplementation((_host, page) =>
      matchesResult({
        data: page === 1
          ? { data: [address], pagination: { total_pages: 2 } }
          : { data: [], pagination: { total_pages: 1 } },
      }),
    );
    await renderWithRouter(<IdentityMatchesSection hostId="a" />);
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockMatches).toHaveBeenLastCalledWith("a", 2);
    expect(screen.queryByText("reception")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Return to first page" }));
    expect(mockMatches).toHaveBeenLastCalledWith("a", 1);
    expect(screen.getByText("reception")).toBeInTheDocument();
  });

  it("shows a skeleton without an empty state while loading", async () => {
    mockMatches.mockReturnValue(matchesResult({ isLoading: true, data: undefined }));
    const { container } = await renderWithRouter(<IdentityMatchesSection hostId="a" />);
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByText("No matches to review.")).not.toBeInTheDocument();
  });

  it("shows an empty state without pagination", async () => {
    mockMatches.mockReturnValue(matchesResult({ data: { data: [] } }));
    await renderWithRouter(<IdentityMatchesSection hostId="a" />);
    expect(screen.getByText("No matches to review.")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("offers a retry when the comparison fails", async () => {
    const refetch = vi.fn();
    mockMatches.mockReturnValue(matchesResult({ isError: true, data: undefined, refetch }));
    await renderWithRouter(<IdentityMatchesSection hostId="a" />);
    expect(screen.getByRole("alert")).toHaveTextContent("Could not compare host identities.");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
  });
});
