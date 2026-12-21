import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  useCorrectDeviceAddress,
  useDeviceAssignments,
  useDevices,
} from "../api/hooks/use-devices";
import { ApiError } from "../api/errors";
import type { components } from "../api/types";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { renderWithRouter } from "../test/utils";
import { DeviceAddressHistory } from "./device-address-history";

vi.mock("../api/hooks/use-devices", () => ({
  useDeviceAssignments: vi.fn(),
  useDevices: vi.fn(),
  useCorrectDeviceAddress: vi.fn(),
}));

type Assignment = components["schemas"]["db.DeviceAddressAssignment"];
type Assignments = ReturnType<typeof useDeviceAssignments>;

const history = vi.mocked(useDeviceAssignments);
const devices = vi.mocked(useDevices);
const correct = vi.mocked(useCorrectDeviceAddress);
const mutateAsync = vi.fn();
const refetchDevices = vi.fn();

const current: Assignment = {
  id: "asg-1",
  host_id: "host-1",
  host_available: true,
  ip_address: "192.0.2.10",
  current_mac: "00:11:22:33:44:55",
  identity_revision: 0,
};

let rows: Assignment[] = [];
const listed = () =>
  ({
    data: { data: rows },
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
  }) as unknown as Assignments;

// More devices than the inventory shows on one page; the target is last.
const inventory = [
  { id: "d1", name: "Laptop", host_count: 2 },
  ...Array.from({ length: 30 }, (_, i) => ({
    id: `other-${i}`,
    name: `Switch ${i}`,
    host_count: 1,
  })),
  { id: "printer", name: "Office printer", host_count: 2, tags: ["floor-2"], addresses: [{ address: "192.0.2.25" }, { address: "2001:db8::25" }] },
];

function setDevices(overrides: Record<string, unknown> = {}) {
  devices.mockReturnValue({
    data: inventory,
    isLoading: false,
    isError: false,
    refetch: refetchDevices,
    ...overrides,
  } as unknown as ReturnType<typeof useDevices>);
}

// Re-renders the history as a background refetch would.
function Harness() {
  const [n, setN] = useState(0);
  return (
    <>
      <button type="button" className="sr-only" onClick={() => setN(n + 1)}>
        refetch
      </button>
      <DeviceAddressHistory id="d1" name="Laptop" />
    </>
  );
}
const bump = () =>
  fireEvent.click(screen.getByRole("button", { name: "refetch" }));

async function openReview(assignment = current) {
  const user = userEvent.setup();
  await renderWithRouter(<Harness />);
  await user.click(
    screen.getByRole("button", { name: "IP assignment history" }),
  );
  await user.click(
    screen.getByRole("button", { name: `Correct ${assignment.ip_address}` }),
  );
  return { user, dialog: screen.getByRole("dialog") };
}

async function chooseTarget(
  user: ReturnType<typeof userEvent.setup>,
  dialog: HTMLElement,
) {
  await user.type(
    within(dialog).getByRole("searchbox", { name: "Destination device" }),
    "floor-2",
  );
  await user.click(
    within(dialog).getByRole("radio", { name: /Office printer/ }),
  );
}

describe("address correction", () => {
  beforeEach(() => {
    resetAuthForTests();
    markSessionKnown();
    rows = [current];
    history.mockReset().mockImplementation(listed);
    setDevices();
    refetchDevices.mockReset();
    mutateAsync.mockReset().mockResolvedValue({ device_id: "printer" });
    correct.mockReset().mockReturnValue({
      mutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useCorrectDeviceAddress>);
  });

  it("offers correction only on current assignments with a reviewed revision", async () => {
    rows = [
      current,
      {
        ...current,
        id: "old",
        ip_address: "192.0.2.20",
        ended_at: "2026-01-01T00:00:00Z",
      },
      {
        ...current,
        id: "unknown",
        ip_address: "192.0.2.30",
        identity_revision: undefined,
      },
    ];
    const user = userEvent.setup();
    await renderWithRouter(<Harness />);
    await user.click(
      screen.getByRole("button", { name: "IP assignment history" }),
    );
    expect(
      screen.getByRole("button", { name: "Correct 192.0.2.10" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Correct 192.0.2.20" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Correct 192.0.2.30" }),
    ).toBeNull();
  });

  it("labels merged-in assignments and offers no correction on them", async () => {
    rows = [
      { ...current, recorded_device_id: "d1" },
      {
        ...current,
        id: "inherited",
        host_id: "host-2",
        ip_address: "192.0.2.40",
        recorded_device_id: "merged-device-id",
      },
    ];
    const user = userEvent.setup();
    await renderWithRouter(<Harness />);
    await user.click(
      screen.getByRole("button", { name: "IP assignment history" }),
    );
    const [own, inherited] = screen.getAllByRole("listitem");
    expect(own).not.toHaveTextContent("merged device");
    expect(
      within(own).getByRole("button", { name: "Correct 192.0.2.10" }),
    ).toBeInTheDocument();
    expect(inherited).toHaveTextContent(
      "Recorded for merged device merged-device-id",
    );
    expect(within(inherited).queryByRole("button")).toBeNull();
    expect(
      within(inherited).queryByRole("link", { name: /merged/ }),
    ).toBeNull();
  });

  it("hides correction on a read-only history but keeps its rows", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<DeviceAddressHistory id="d1" readOnly />);
    await user.click(
      screen.getByRole("button", { name: "IP assignment history" }),
    );
    expect(screen.getByText("192.0.2.10")).toBeInTheDocument();
    expect(screen.getByText("Current")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Correct/ })).toBeNull();
  });

  it("hides correction from sessions that cannot write hosts", async () => {
    markSignedIn({
      display_name: "Ada",
      auth_method: "oidc",
      role: "operator",
    });
    const user = userEvent.setup();
    await renderWithRouter(<Harness />);
    await user.click(
      screen.getByRole("button", { name: "IP assignment history" }),
    );
    expect(screen.getByText("Current")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Correct/ })).toBeNull();
  });

  it("clears a selected destination when its address changes", async () => {
    const { user, dialog } = await openReview();
    await chooseTarget(user, dialog);
    const radio = within(dialog).getByRole("radio", { name: /Office printer/ });
    expect(radio).toBeChecked();
    setDevices({ data: inventory.map(d => d.id === "printer"
      ? { ...d, addresses: [{ address: "192.0.2.99" }] } : d) });
    bump();
    expect(within(dialog).getByText("192.0.2.99")).toBeInTheDocument();
    expect(radio).not.toBeChecked();
  });

  it("moves to a device found beyond the first page and binds to revision zero", async () => {
    const { user, dialog } = await openReview();
    const facts = within(dialog).getByLabelText("Reviewed assignment");
    expect(facts).toHaveTextContent("192.0.2.10");
    expect(facts).toHaveTextContent("00:11:22:33:44:55");
    expect(facts).toHaveTextContent("FromLaptop");

    // The source device is never offered as a destination.
    await user.type(
      within(dialog).getByRole("searchbox", { name: "Destination device" }),
      "lap",
    );
    expect(
      within(dialog).getByText("No other device matches."),
    ).toBeInTheDocument();
    await user.clear(within(dialog).getByRole("searchbox"));
    expect(within(dialog).getAllByRole("radio", { name: /Switch/ })).toHaveLength(30);
    await user.type(within(dialog).getByRole("searchbox"), "192.0.2.25");
    expect(within(dialog).getByRole("radio", { name: /Office printer/ })).toBeInTheDocument();
    await user.clear(within(dialog).getByRole("searchbox"));
    await user.type(within(dialog).getByRole("searchbox"), "other-29");
    expect(within(dialog).getByText("Switch 29")).toBeInTheDocument();
    await user.clear(within(dialog).getByRole("searchbox"));
    await chooseTarget(user, dialog);

    const next = within(dialog).getByRole("button", { name: "Review change" });
    expect(next).toBeDisabled();
    await user.type(within(dialog).getByLabelText(/Reason/), "   ");
    expect(next).toBeDisabled();
    await user.type(within(dialog).getByLabelText(/Reason/), "Wrong MAC match");
    await user.click(next);

    expect(facts).toHaveTextContent("ToOffice printer");
    expect(within(facts).getByText("192.0.2.25, 2001:db8::25")).toBeInTheDocument();
    expect(within(facts).getByText("printer")).toBeInTheDocument();
    expect(dialog).toHaveTextContent("MAC record moves with the address");
    expect(facts).toHaveTextContent("ReasonWrong MAC match");
    expect(dialog).toHaveTextContent(
      "192.0.2.10 leaves Laptop now. Its earlier assignment, observations and service history stay with Laptop.",
    );
    expect(dialog).toHaveTextContent("Office printer takes over the address");
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm move" }),
    );

    expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
      deviceId: "d1",
      hostId: "host-1",
      body: {
        assignment_id: "asg-1",
        identity_revision: 0,
        reason: "Wrong MAC match",
        target_device_id: "printer",
      },
    });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      await screen.findByText("192.0.2.10 moved to Office printer."),
    ).toBeInTheDocument();
  });

  it("splits into a new named device within the server limits", async () => {
    rows = [{ ...current, identity_revision: 7, current_mac: undefined }];
    const { user, dialog } = await openReview();
    expect(
      within(dialog).getByLabelText("Reviewed assignment"),
    ).toHaveTextContent("No MAC recorded");
    await user.click(
      within(dialog).getByRole("radio", { name: "Split into a new device" }),
    );
    const name = within(dialog).getByLabelText("New device name");
    const reason = within(dialog).getByLabelText(/Reason/);
    expect(name).toHaveAttribute("maxLength", "255");
    expect(reason).toHaveAttribute("maxLength", "500");
    await user.type(name, "  Guest phone ");
    await user.type(reason, "Different owner");
    await user.click(
      within(dialog).getByRole("button", { name: "Review change" }),
    );
    expect(dialog).toHaveTextContent(
      "A new device named Guest phone is created",
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm split" }),
    );
    expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
      deviceId: "d1",
      hostId: "host-1",
      body: {
        assignment_id: "asg-1",
        identity_revision: 7,
        reason: "Different owner",
        new_device_name: "Guest phone",
      },
    });
  });

  it("sends one request when confirm is pressed twice", async () => {
    let finish: (v: unknown) => void = () => {};
    mutateAsync.mockReturnValue(new Promise((resolve) => (finish = resolve)));
    const { user, dialog } = await openReview();
    await chooseTarget(user, dialog);
    await user.type(within(dialog).getByLabelText(/Reason/), "dup");
    await user.click(
      within(dialog).getByRole("button", { name: "Review change" }),
    );
    const confirm = within(dialog).getByRole("button", {
      name: "Confirm move",
    });
    await user.click(confirm);
    await user.click(confirm);
    expect(mutateAsync).toHaveBeenCalledOnce();
    await act(async () => finish({ device_id: "printer" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("clears hidden destinations on search, mode changes and back", async () => {
    const { user, dialog } = await openReview();
    const q = within(dialog);
    await user.type(q.getByLabelText(/Reason/), "Correct link");
    const review = () => q.getByRole("button", { name: "Review change" });
    await chooseTarget(user, dialog);
    await user.clear(q.getByRole("searchbox"));
    expect(review()).toBeDisabled();
    await chooseTarget(user, dialog);
    await user.click(q.getByRole("radio", { name: /Split into/ }));
    await user.click(q.getByRole("radio", { name: /Move to/ }));
    expect(review()).toBeDisabled();
    await chooseTarget(user, dialog);
    await user.click(review());
    await user.click(q.getByRole("button", { name: "Back" }));
    expect(review()).toBeDisabled();
  });

  it("shows ownership conflicts inline while the assignment is unchanged", async () => {
    mutateAsync.mockRejectedValue(
      new ApiError(409, { message: "MAC belongs to another device" }),
    );
    const { user, dialog } = await openReview();
    await chooseTarget(user, dialog);
    await user.type(within(dialog).getByLabelText(/Reason/), "stale");
    await user.click(
      within(dialog).getByRole("button", { name: "Review change" }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm move" }),
    );
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "MAC belongs to another device",
    );
    expect(dialog).toHaveTextContent("stale");
  });

  it("keeps the review open on other errors", async () => {
    mutateAsync.mockRejectedValue(
      new ApiError(500, { message: "database down" }),
    );
    const { user, dialog } = await openReview();
    await chooseTarget(user, dialog);
    await user.type(within(dialog).getByLabelText(/Reason/), "retry later");
    await user.click(
      within(dialog).getByRole("button", { name: "Review change" }),
    );
    await user.click(
      within(dialog).getByRole("button", { name: "Confirm move" }),
    );
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "database down",
    );
    expect(
      within(dialog).getByRole("button", { name: "Confirm move" }),
    ).toBeEnabled();
  });

  it.each([
    ["a new revision", { identity_revision: 1 }],
    ["a different MAC", { current_mac: "66:77:88:99:aa:bb" }],
    ["an ended assignment", { ended_at: "2026-02-01T00:00:00Z" }],
  ])("closes a review that went stale after %s", async (_, change) => {
    const { dialog } = await openReview();
    expect(dialog).toBeInTheDocument();
    rows = [{ ...current, ...change }];
    bump();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(
      await screen.findByText(/192\.0\.2\.10 changed\. Review closed/),
    ).toBeInTheDocument();
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("closes a review whose assignment disappears", async () => {
    await openReview();
    rows = [];
    bump();
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("shows loading and retry states for the device search", async () => {
    setDevices({ isLoading: true, data: undefined });
    const { dialog } = await openReview();
    expect(within(dialog).getByText("Loading devices…")).toBeInTheDocument();
    setDevices({ isError: true, data: undefined });
    await userEvent.setup().type(within(dialog).getByRole("searchbox"), "x");
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "Could not load devices.",
    );
    await userEvent
      .setup()
      .click(within(dialog).getByRole("button", { name: "Retry" }));
    expect(refetchDevices).toHaveBeenCalledOnce();
  });
});
