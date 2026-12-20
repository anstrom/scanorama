import { useState } from "react";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/errors";
import {
  useDecideHostIdentityMatch,
  useHostIdentityMatches,
} from "../../api/hooks/use-host-identity-matches";
import { useCan } from "../../lib/permissions";
import { renderWithRouter } from "../../test/utils";
import { IdentityMatchesSection } from "./identity-matches-section";

vi.mock("../../api/hooks/use-host-identity-matches", () => ({
  useHostIdentityMatches: vi.fn(),
  useDecideHostIdentityMatch: vi.fn(),
}));
vi.mock("../../lib/permissions", () => ({ useCan: vi.fn() }));

const mockMatches = vi.mocked(useHostIdentityMatches);
const mockDecide = vi.mocked(useDecideHostIdentityMatch);
const mockCan = vi.mocked(useCan);
const mutateAsync = vi.fn();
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
    mockCan.mockReset().mockReturnValue(false);
    mutateAsync.mockReset().mockResolvedValue(undefined);
    mockDecide.mockReset().mockReturnValue(
      { mutateAsync, isPending: false } as unknown as ReturnType<typeof useDecideHostIdentityMatch>,
    );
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

  describe("review decisions", () => {
    const hostId = "a1111111-1111-4111-8111-111111111111";
    // The peer is linked to a device; the selected host is not.
    const pair = {
      ...address,
      evidence_version: "v1",
      selected_ip_address: "192.0.2.5",
    };
    const unlinked = { ...pair, device_id: undefined, device_name: undefined };
    const show = (match: object) =>
      mockMatches.mockReturnValue(matchesResult({ data: { data: [match] } }));
    const open = (name: RegExp) => userEvent.click(screen.getByRole("button", { name }));

    beforeEach(() => {
      mockCan.mockReturnValue(true);
      show(pair);
    });

    it("asks for hosts write access and hides the actions without it", async () => {
      mockCan.mockReturnValue(false);
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      expect(mockCan).toHaveBeenCalledWith("POST", `/hosts/${hostId}/identity-matches`);
      expect(screen.queryByRole("button")).not.toBeInTheDocument();
    });

    it("offers no decision for a comparison without a version", async () => {
      show({ ...pair, evidence_version: undefined });
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      expect(screen.queryByRole("button")).not.toBeInTheDocument();
    });

    it("previews both addresses and the owner before merging into the existing device", async () => {
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Merge with 192\.0\.2\.10$/);
      const form = within(screen.getByRole("form", { name: "Merge these addresses?" }));
      expect(form.getByText("This host").nextElementSibling).toHaveTextContent("192.0.2.5, no device");
      expect(form.getByText("Other host").nextElementSibling)
        .toHaveTextContent("192.0.2.10, device Office printer");
      expect(form.getByText(/Both addresses will belong to/)).toHaveTextContent(
        "Both addresses will belong to Office printer. No existing device link is replaced.",
      );
      expect(form.queryByRole("textbox")).not.toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();

      await userEvent.click(form.getByRole("button", { name: "Confirm merge" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId,
        otherId: address.host_id,
        action: "merge",
        evidenceVersion: "v1",
        deviceName: undefined,
      });
      expect(await screen.findByText("Addresses merged.")).toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
    });

    it("keeps the selected host's device as the owner", async () => {
      show({ ...unlinked, selected_device_id: "device-2", selected_device_name: "Lab switch" });
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Merge with/);
      const form = within(screen.getByRole("form"));
      expect(form.getByText("This host").nextElementSibling)
        .toHaveTextContent("192.0.2.5, device Lab switch");
      expect(form.getByText("Other host").nextElementSibling).toHaveTextContent("192.0.2.10, no device");
      expect(form.getByText(/Both addresses will belong to/)).toHaveTextContent("Lab switch");
      expect(form.queryByRole("textbox")).not.toBeInTheDocument();
    });

    it("requires a trimmed device name of at most 255 characters when neither host is linked", async () => {
      show(unlinked);
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Merge with/);
      expect(screen.getByText(/A new device will own both/)).toBeInTheDocument();
      const name = screen.getByRole("textbox", { name: "New device name" });
      expect(name).toHaveFocus();
      expect(name).toHaveAttribute("maxlength", "255");

      await userEvent.type(name, "   ");
      await userEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
      expect(screen.getByRole("alert")).toHaveTextContent("Enter a name for the new device.");
      expect(name).toBeInvalid();
      expect(mutateAsync).not.toHaveBeenCalled();

      await userEvent.type(name, "Lab printer  ");
      await userEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ action: "merge", deviceName: "Lab printer" }),
      );
    });

    it("offers only Keep separate when both hosts are linked, and never sends a name", async () => {
      show({ ...pair, selected_device_id: "device-2", selected_device_name: "Lab switch" });
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      expect(screen.getByText(/cannot be merged/)).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /^Merge/ })).not.toBeInTheDocument();

      await open(/^Keep separate from 192\.0\.2\.10$/);
      const form = within(screen.getByRole("form", { name: "Keep these addresses separate?" }));
      expect(form.getByText(/hidden until it shares a new kind of evidence/)).toHaveTextContent(
        "Device links stay as they are.",
      );
      expect(form.queryByRole("textbox")).not.toBeInTheDocument();
      await userEvent.click(form.getByRole("button", { name: "Confirm keep separate" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId,
        otherId: address.host_id,
        action: "keep_separate",
        evidenceVersion: "v1",
        deviceName: undefined,
      });
      expect(await screen.findByText("Addresses kept separate.")).toBeInTheDocument();
    });

    it("cancels without deciding", async () => {
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Keep separate from/);
      await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: /^Merge with/ })).toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
    });

    it("withdraws an open confirmation when a background refresh changes the comparison", async () => {
      function Refreshing() {
        const [, refresh] = useState(0);
        return (
          <>
            <button type="button" onClick={() => refresh((n) => n + 1)}>Refresh</button>
            <IdentityMatchesSection hostId={hostId} />
          </>
        );
      }
      show(unlinked);
      await renderWithRouter(<Refreshing />);
      await open(/^Merge with/);
      await userEvent.type(screen.getByRole("textbox"), "Lab printer");

      // An unchanged refresh keeps the confirmation and what was typed.
      await open(/^Refresh$/);
      expect(screen.getByRole("textbox")).toHaveValue("Lab printer");

      show({ ...pair, evidence_version: "v2" });
      await open(/^Refresh$/);
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /^Confirm/ })).not.toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("This comparison changed while you were reviewing it.");
      expect(mutateAsync).not.toHaveBeenCalled();

      // Returning to the original evidence must not reopen the form.
      show(unlinked);
      await open(/^Refresh$/);
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.getByRole("status")).toHaveTextContent("This comparison changed");
      show({ ...pair, evidence_version: "v2" });
      await open(/^Refresh$/);

      // Choosing again confirms the comparison now on screen.
      await open(/^Merge with/);
      expect(screen.getByText(/Both addresses will belong to/)).toHaveTextContent("Office printer");
      await userEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ evidenceVersion: "v2", deviceName: undefined }),
      );
    });

    it.each([409, 404])("closes the confirmation and asks for another look on a %i", async (status) => {
      mutateAsync.mockRejectedValue(new ApiError(status, { message: "changed" }));
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Merge with/);
      await userEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
      expect(await screen.findByText(/This comparison changed\. Check the latest details/))
        .toBeInTheDocument();
      expect(screen.queryByRole("form")).not.toBeInTheDocument();
      expect(screen.queryByText("Addresses merged.")).not.toBeInTheDocument();
    });

    it("keeps the confirmation open with the server's message on another failure", async () => {
      mutateAsync.mockRejectedValue(new ApiError(500, { message: "database unavailable" }));
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Keep separate from/);
      await userEvent.click(screen.getByRole("button", { name: "Confirm keep separate" }));
      expect(await screen.findByRole("alert")).toHaveTextContent("database unavailable");
      expect(screen.getByRole("form")).toBeInTheDocument();
      expect(screen.queryByText("Addresses kept separate.")).not.toBeInTheDocument();
    });

    it("blocks a second submit while the decision is being saved", async () => {
      mockDecide.mockReturnValue(
        { mutateAsync, isPending: true } as unknown as ReturnType<typeof useDecideHostIdentityMatch>,
      );
      await renderWithRouter(<IdentityMatchesSection hostId={hostId} />);
      await open(/^Merge with/);
      expect(screen.getByRole("button", { name: "Confirm merge" })).toBeDisabled();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
    });
  });
});
