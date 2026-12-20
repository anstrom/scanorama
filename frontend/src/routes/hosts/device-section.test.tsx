import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  useDetachHost,
  useDeviceDecisions,
  useDevices,
  useIdentifyHost,
} from "../../api/hooks/use-devices";
import { ApiError } from "../../api/errors";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { ReadOnlyScope } from "../../lib/permissions";
import { renderWithRouter } from "../../test/utils";
import { DeviceSection } from "./device-section";
import type { HostWithDetails } from "./types";

vi.mock("../../api/hooks/use-devices", () => ({
  useDetachHost: vi.fn(),
  useDeviceDecisions: vi.fn(),
  useDevices: vi.fn(),
  useIdentifyHost: vi.fn(),
}));

const identify = vi.mocked(useIdentifyHost);
const mutateAsync = vi.fn();

const unassigned = {
  id: "host-1",
  ip_address: "192.0.2.10",
  mac_address: "00:11:22:33:44:55",
  identity_revision: 0,
} as HostWithDetails;

// Re-renders the section with a new identity revision, as a refetch would.
function Harness({ initial }: { initial: HostWithDetails }) {
  const [h, setH] = useState(initial);
  return (
    <>
      <button
        type="button"
        className="sr-only"
        onClick={() => setH({ ...h, identity_revision: (h.identity_revision ?? 0) + 1 })}
      >
        refetch
      </button>
      <DeviceSection h={h} />
    </>
  );
}

async function openDialog(h: HostWithDetails = unassigned) {
  const user = userEvent.setup();
  await renderWithRouter(<Harness initial={h} />);
  await user.click(screen.getByRole("button", { name: "Identify device" }));
  const dialog = screen.getByRole("dialog", { name: "Identify device for 192.0.2.10" });
  return { user, dialog: within(dialog) };
}

async function fillCreate(
  user: ReturnType<typeof userEvent.setup>,
  dialog: ReturnType<typeof within>,
) {
  await user.type(dialog.getByLabelText("New device name"), "Laptop");
  await user.type(dialog.getByLabelText(/Reason/), "Seen on the desk");
}

describe("DeviceSection identify", () => {
  beforeEach(() => {
    resetAuthForTests();
    markSessionKnown();
    vi.mocked(useDetachHost).mockReturnValue({
      mutateAsync: vi.fn(),
      isPending: false,
    } as unknown as ReturnType<typeof useDetachHost>);
    vi.mocked(useDeviceDecisions).mockReturnValue({
      isLoading: false,
      isError: false,
      data: { data: [], pagination: { total_pages: 1 } },
    } as unknown as ReturnType<typeof useDeviceDecisions>);
    vi.mocked(useDevices).mockReturnValue({
      data: [
        { id: "d1", name: "Office printer", host_count: 1, tags: ["floor-2"] },
        { id: "d2", name: "Router", host_count: 3 },
      ],
      isLoading: false,
      isError: false,
      refetch: vi.fn(),
    } as unknown as ReturnType<typeof useDevices>);
    mutateAsync.mockReset().mockResolvedValue({ device_id: "d9" });
    identify.mockReset().mockReturnValue({
      mutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useIdentifyHost>);
  });

  it("offers identification on an unassigned current host with revision zero", async () => {
    await renderWithRouter(<DeviceSection h={unassigned} />);
    const section = within(screen.getByTestId("device-section"));
    expect(section.getByText("No device assigned.")).toBeInTheDocument();
    expect(section.getByText(/Only this IP address is linked/)).toBeInTheDocument();
    expect(section.getByRole("button", { name: "Identify device" })).toBeInTheDocument();
  });

  it.each([
    ["an assigned host", { device_id: "d1", device_name: "Office printer" }],
    ["a historical host", { retired_at: "2026-01-01T00:00:00Z" }],
    ["a shortened prefix", { stored_ip: "192.0.2.10/16", ip_address: undefined }],
    ["a missing revision", { identity_revision: undefined }],
  ])("hides the action for %s", async (_, overrides) => {
    await renderWithRouter(<DeviceSection h={{ ...unassigned, ...overrides } as HostWithDetails} />);
    expect(screen.queryByRole("button", { name: "Identify device" })).toBeNull();
  });

  it("hides the action from sessions that cannot write hosts", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    await renderWithRouter(<DeviceSection h={unassigned} />);
    expect(screen.queryByRole("button", { name: "Identify device" })).toBeNull();
  });

  it("hides the action in a read-only scope", async () => {
    await renderWithRouter(
      <ReadOnlyScope>
        <DeviceSection h={unassigned} />
      </ReadOnlyScope>,
    );
    expect(screen.queryByRole("button", { name: "Identify device" })).toBeNull();
  });

  it("creates a new device with the reviewed revision and reason", async () => {
    const { user, dialog } = await openDialog();
    expect(dialog.getByText(/MAC ownership does not change/)).toBeInTheDocument();
    const submit = dialog.getByRole("button", { name: "Create device" });
    expect(submit).toBeDisabled();
    await fillCreate(user, dialog);
    await user.click(submit);
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "host-1",
      body: { identity_revision: 0, reason: "Seen on the desk", new_device_name: "Laptop" },
    });
    expect(await screen.findByText("192.0.2.10 now belongs to new device Laptop.")).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("clears a destination removed during review and keeps the reason", async () => {
    const { user, dialog } = await openDialog();
    await user.click(dialog.getByRole("radio", { name: "Link to an existing device" }));
    await user.click(dialog.getByRole("radio", { name: /Office printer/ }));
    await user.type(dialog.getByLabelText(/Reason/), "Same asset tag");
    expect(dialog.getByRole("button", { name: "Link device" })).toBeEnabled();
    vi.mocked(useDevices).mockReturnValue({ data: [] } as unknown as ReturnType<typeof useDevices>);
    await user.type(dialog.getByLabelText(/Reason/), "!");
    expect(dialog.getByRole("button", { name: "Link device" })).toBeDisabled();
    expect(dialog.getByLabelText(/Reason/)).toHaveValue("Same asset tag!");
  });

  it("links to an existing device found by search", async () => {
    const { user, dialog } = await openDialog();
    await user.click(dialog.getByRole("radio", { name: "Link to an existing device" }));
    await user.type(dialog.getByRole("searchbox", { name: "Existing device" }), "floor-2");
    expect(dialog.queryByRole("radio", { name: /Router/ })).toBeNull();
    await user.click(dialog.getByRole("radio", { name: /Office printer/ }));
    await user.type(dialog.getByLabelText(/Reason/), "Same asset tag");
    await user.click(dialog.getByRole("button", { name: "Link device" }));
    const body = mutateAsync.mock.calls[0][0].body;
    expect(body).toEqual({ identity_revision: 0, reason: "Same asset tag", target_device_id: "d1" });
    expect(body).not.toHaveProperty("new_device_name");
    expect(await screen.findByText("192.0.2.10 now belongs to Office printer.")).toBeInTheDocument();
  });

  it("sends one request when submitted twice", async () => {
    let resolve: (v: unknown) => void = () => {};
    mutateAsync.mockReturnValue(new Promise((r) => (resolve = r)));
    const { user, dialog } = await openDialog();
    await fillCreate(user, dialog);
    const form = dialog.getByRole("button", { name: "Create device" }).closest("form")!;
    act(() => {
      form.requestSubmit();
      form.requestSubmit();
    });
    expect(mutateAsync).toHaveBeenCalledTimes(1);
    await act(async () => resolve({ device_id: "d9" }));
  });

  it("keeps the form and shows the error on a server failure", async () => {
    mutateAsync.mockRejectedValue(new ApiError(500, { message: "database unavailable" }));
    const { user, dialog } = await openDialog();
    await fillCreate(user, dialog);
    await user.click(dialog.getByRole("button", { name: "Create device" }));
    expect(dialog.getByRole("alert")).toHaveTextContent("database unavailable");
    expect(dialog.getByLabelText("New device name")).toHaveValue("Laptop");
    expect(dialog.getByLabelText(/Reason/)).toHaveValue("Seen on the desk");
  });

  it("preserves input on conflict until refreshed data shows a stale review", async () => {
    mutateAsync.mockRejectedValue(new ApiError(409, { message: "Review conflict" }));
    const { user, dialog } = await openDialog();
    await fillCreate(user, dialog);
    await user.click(dialog.getByRole("button", { name: "Create device" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("Review conflict");
    expect(dialog.getByLabelText(/Reason/)).toHaveValue("Seen on the desk");
    fireEvent.click(screen.getByRole("button", { name: "refetch", hidden: true }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("closes the review when the host changes underneath it", async () => {
    await openDialog();
    // A click reaches past the modal's backdrop, as a background refetch would.
    fireEvent.click(screen.getByRole("button", { name: "refetch", hidden: true }));
    expect(await screen.findByText(/192\.0\.2\.10 changed while you were reviewing it/)).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(mutateAsync).not.toHaveBeenCalled();
  });
});
