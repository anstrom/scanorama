import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDeviceMergePreview, useDevices, useMergeDevices } from "../api/hooks/use-devices";
import { ApiError } from "../api/errors";
import type { components } from "../api/types";
import { renderWithRouter } from "../test/utils";
import { DeviceMergeDialog } from "./device-merge";

vi.mock("../api/hooks/use-devices", () => ({
  useDevices: vi.fn(),
  useDeviceMergePreview: vi.fn(),
  useMergeDevices: vi.fn(),
}));

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));
vi.mock("../components/toast-provider", () => ({
  ToastProvider: ({ children }: { children: ReactNode }) => children,
  useToast: () => ({ toast }),
}));

type Preview = components["schemas"]["db.DeviceMergePreview"];

const SOURCE = "aaaaaaaa-0000-4000-8000-000000000001";
const TARGET = "bbbbbbbb-0000-4000-8000-000000000002";
const OTHER = "cccccccc-0000-4000-8000-000000000003";
const VERSION = "a".repeat(64);

const mergeAsync = vi.fn();
const refetchPreview = vi.fn();
const onClose = vi.fn();
let preview: Preview;
let previewState: Record<string, unknown>;

const basePreview = (): Preview => ({
  evidence_version: VERSION,
  source: { id: SOURCE, name: "Old laptop" },
  target: { id: TARGET, name: "Laptop" },
  addresses: [
    { host_id: "h1", assignment_id: "a1", ip_address: "192.0.2.10", mac_address: "00:11:22:33:44:55" },
  ],
  target_addresses: [{ host_id: "h2", assignment_id: "a2", ip_address: "192.0.2.20" }],
  macs: ["00:11:22:33:44:55"],
  names: [{ name: "old-laptop.local", source: "mdns" }],
  result: { tags: ["lab"], notes: "Kept notes", manual_os_family: "Linux" },
  conflicts: [],
  shared_macs: [],
  pending_mac_comparisons: 0,
});

beforeEach(() => {
  vi.clearAllMocks();
  preview = basePreview();
  previewState = {};
  vi.mocked(useDevices).mockReturnValue({
    data: [
      { id: SOURCE, name: "Old laptop", host_count: 1 },
      { id: TARGET, name: "Laptop", host_count: 1 },
      { id: OTHER, name: "Printer", host_count: 1 },
    ],
    isLoading: false,
    isError: false,
    refetch: vi.fn(),
  } as unknown as ReturnType<typeof useDevices>);
  vi.mocked(useDeviceMergePreview).mockImplementation(
    () =>
      ({
        data: preview,
        isLoading: false,
        isError: false,
        isFetching: false,
        error: null,
        refetch: refetchPreview,
        ...previewState,
      }) as unknown as ReturnType<typeof useDeviceMergePreview>,
  );
  vi.mocked(useMergeDevices).mockReturnValue({
    mutateAsync: mergeAsync,
    isPending: false,
  } as unknown as ReturnType<typeof useMergeDevices>);
});

// Re-renders the dialog as a background preview refetch would.
function Harness() {
  const [n, setN] = useState(0);
  return (
    <>
      <button type="button" className="sr-only" onClick={() => setN(n + 1)}>
        refetch
      </button>
      <DeviceMergeDialog deviceId={SOURCE} deviceName="Old laptop" onClose={onClose} />
    </>
  );
}
const bump = () => fireEvent.click(screen.getByRole("button", { name: "refetch" }));

async function open(target = "Laptop") {
  const user = userEvent.setup();
  await renderWithRouter(<Harness />);
  await user.click(screen.getByRole("radio", { name: new RegExp(target) }));
  return user;
}

async function confirmReview(user: ReturnType<typeof userEvent.setup>, reason = "Same machine, new NIC") {
  await user.type(screen.getByRole("textbox", { name: /reason/i }), reason);
  await user.click(screen.getByRole("checkbox", { name: /I reviewed this preview/ }));
}

describe("DeviceMergeDialog", () => {
  it("shows the direction, IDs and everything the merge changes", async () => {
    preview.shared_macs = ["00:11:22:33:44:55"];
    preview.pending_mac_comparisons = 2;
    await open();

    expect(useDeviceMergePreview).toHaveBeenLastCalledWith(SOURCE, TARGET);
    const direction = screen.getByLabelText("Merge direction");
    expect(direction).toHaveTextContent(`RetiredOld laptop${SOURCE}`);
    expect(direction).toHaveTextContent(`KeptLaptop${TARGET}`);

    expect(
      within(screen.getByRole("list", { name: "Addresses moving" })).getByText("192.0.2.10"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("list", { name: "Addresses already on the target" })).getByText("192.0.2.20"),
    ).toBeInTheDocument();
    expect(screen.getByText("old-laptop.local")).toBeInTheDocument();
    const result = screen.getByRole("region", { name: "Target settings after the merge" });
    expect(result).toHaveTextContent("lab");
    expect(result).toHaveTextContent("Kept notes");
    expect(result).toHaveTextContent("Linux");

    const warnings = screen.getByRole("note", { name: "Merge warnings" });
    expect(warnings).toHaveTextContent("Shared MAC 00:11:22:33:44:55");
    expect(warnings).toHaveTextContent("2 pending MAC comparisons");
    expect(screen.getByRole("region", { name: "History" })).toHaveTextContent(
      /stay recorded under Old laptop/,
    );
  });

  it("merges another device into this one when the direction is reversed", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<Harness />);
    preview = {
      ...basePreview(),
      source: { id: OTHER, name: "Printer" },
      target: { id: SOURCE, name: "Old laptop" },
    };
    await user.click(screen.getByRole("radio", { name: "Merge another device into this one" }));
    await user.click(screen.getByRole("radio", { name: /Printer/ }));
    expect(useDeviceMergePreview).toHaveBeenLastCalledWith(OTHER, SOURCE);
    const direction = screen.getByLabelText("Merge direction");
    expect(direction).toHaveTextContent(`RetiredPrinter${OTHER}`);
    expect(direction).toHaveTextContent(`KeptOld laptop${SOURCE}`);
  });

  it("requires a reason and confirmation, and submits the reviewed evidence once", async () => {
    let resolve!: () => void;
    mergeAsync.mockImplementation(
      () =>
        new Promise<void>((r) => {
          resolve = r;
        }),
    );
    const user = await open();
    const merge = screen.getByRole("button", { name: "Merge devices" });
    expect(merge).toBeDisabled();

    await user.type(screen.getByRole("textbox", { name: /reason/i }), "Same machine");
    expect(merge).toBeDisabled();
    await user.click(screen.getByRole("checkbox", { name: /I reviewed this preview/ }));
    expect(merge).toBeEnabled();

    fireEvent.click(merge);
    fireEvent.click(merge);
    expect(mergeAsync).toHaveBeenCalledTimes(1);
    expect(mergeAsync).toHaveBeenCalledWith({
      sourceId: SOURCE,
      targetId: TARGET,
      evidenceVersion: VERSION,
      reason: "Same machine",
    });
    expect(screen.getByRole("button", { name: "Close merge" })).toBeDisabled();

    await act(async () => resolve());
    expect(toast.success).toHaveBeenCalledWith("Old laptop merged into Laptop.");
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("withholds confirmation until the preview loads", async () => {
    previewState = { isLoading: true, data: undefined };
    await open();
    expect(screen.getByText("Loading merge preview…")).toBeInTheDocument();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Merge devices" })).not.toBeInTheDocument();
  });

  it("allows reviewing two devices without current addresses", async () => {
    preview.addresses = [];
    preview.target_addresses = [];
    const user = await open();
    expect(screen.getByText("No current addresses move.")).toBeInTheDocument();
    expect(screen.getByText("The target has no current addresses.")).toBeInTheDocument();
    await confirmReview(user);
    expect(screen.getByRole("button", { name: "Merge devices" })).toBeEnabled();
  });

  it("blocks a merge while settings conflict or an address needs review", async () => {
    preview.conflicts = ["tags", "manual_os"];
    preview.addresses = [{ host_id: "h1", ip_address: "192.0.2.0", stored_ip: "192.0.2.0/30" }];
    await open();
    const blocked = screen.getByRole("alert", { name: "Merge blocked" });
    expect(blocked).toHaveTextContent("100 distinct tags or fewer");
    expect(blocked).toHaveTextContent("Both devices set Operating system differently");
    expect(blocked).toHaveTextContent("prefix");
    expect(screen.getByRole("checkbox", { name: /I reviewed this preview/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Merge devices" })).toBeDisabled();
  });

  it("blocks a preview that belongs to other devices than the ones selected", async () => {
    preview.target = { id: OTHER, name: "Printer" };
    await open();
    expect(screen.getByRole("alert", { name: "Merge blocked" }))
      .toHaveTextContent("The preview does not match the selected devices");
    expect(screen.getByRole("button", { name: "Merge devices" })).toBeDisabled();
  });

  it("voids the confirmation when the preview changes after review", async () => {
    const user = await open();
    await confirmReview(user);
    expect(screen.getByRole("button", { name: "Merge devices" })).toBeEnabled();

    preview = { ...basePreview(), target: { id: TARGET, name: "Renamed" }, evidence_version: "b".repeat(64) };
    bump();
    expect(screen.getByLabelText("Merge direction")).toHaveTextContent("KeptRenamed");
    expect(screen.getByRole("alert")).toHaveTextContent("The devices changed since you confirmed");
    expect(screen.getByRole("checkbox", { name: /I reviewed this preview/ })).not.toBeChecked();
    expect(screen.getByRole("button", { name: "Merge devices" })).toBeDisabled();

    await user.click(screen.getByRole("checkbox", { name: /I reviewed this preview/ }));
    await user.click(screen.getByRole("button", { name: "Merge devices" }));
    expect(mergeAsync).toHaveBeenCalledWith(expect.objectContaining({ evidenceVersion: "b".repeat(64) }));
  });

  it("holds the confirmation while the preview refreshes", async () => {
    const user = await open();
    await confirmReview(user);
    previewState = { isFetching: true };
    bump();
    expect(screen.getByRole("button", { name: "Merge devices" })).toBeDisabled();
  });

  it("asks for a fresh review when the server rejects a stale merge", async () => {
    mergeAsync.mockRejectedValue(new ApiError(409, { message: "device merge review is stale" }));
    const user = await open();
    await confirmReview(user);
    await user.click(screen.getByRole("button", { name: "Merge devices" }));

    expect(screen.getByRole("alert")).toHaveTextContent(/review is stale.*review the refreshed preview/);
    expect(refetchPreview).toHaveBeenCalled();
    expect(screen.getByRole("checkbox", { name: /I reviewed this preview/ })).not.toBeChecked();
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Close merge" })).toBeEnabled();
  });

  it("shows a preview error with a retry", async () => {
    previewState = {
      data: undefined,
      isError: true,
      error: new ApiError(409, { message: "device is already merged" }),
    };
    const user = await open();
    expect(screen.getByRole("alert")).toHaveTextContent("device is already merged");
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetchPreview).toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Merge devices" })).not.toBeInTheDocument();
  });

  it("resets the reason and confirmation when the other device changes", async () => {
    const user = await open();
    await confirmReview(user);
    await user.click(screen.getByRole("radio", { name: /Printer/ }));
    expect(useDeviceMergePreview).toHaveBeenLastCalledWith(SOURCE, OTHER);
    expect(screen.getByRole("textbox", { name: /reason/i })).toHaveValue("");
    expect(screen.getByRole("checkbox", { name: /I reviewed this preview/ })).not.toBeChecked();
  });
});
