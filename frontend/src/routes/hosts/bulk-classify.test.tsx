import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ToastProvider } from "../../components/toast-provider";
import { BulkDeviceTypeDialog, BulkOSDialog, ReclassifyAllDialog } from "./bulk-classify";

vi.mock("../../api/hooks/use-hosts", () => ({
  useBulkSetDeviceType: vi.fn(),
  useBulkSetHostOS: vi.fn(),
  useReclassifyAllDeviceTypes: vi.fn(),
}));

import {
  useBulkSetDeviceType,
  useBulkSetHostOS,
  useReclassifyAllDeviceTypes,
} from "../../api/hooks/use-hosts";

function mockMutation<T extends (...args: never[]) => unknown>(hook: T, mutateAsync: ReturnType<typeof vi.fn>) {
  vi.mocked(hook).mockReturnValue({ mutateAsync, isPending: false } as unknown as ReturnType<T>);
  return mutateAsync;
}

const ids = { hostIds: ["a", "b"] };

describe("BulkDeviceTypeDialog", () => {
  beforeEach(() => vi.clearAllMocks());

  it("defaults to automatic and reports the result", async () => {
    const mutateAsync = mockMutation(
      useBulkSetDeviceType,
      vi.fn().mockResolvedValue({ updated: 2, device_type: "automatic" }),
    );
    const onDone = vi.fn();
    render(
      <ToastProvider>
        <BulkDeviceTypeDialog scope={ids} count={2} onClose={vi.fn()} onDone={onDone} />
      </ToastProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Apply to 2 hosts" }));
    expect(mutateAsync).toHaveBeenCalledWith({ scope: ids, deviceType: "automatic" });
    expect(await screen.findByText("2 hosts reclassified automatically.")).toBeInTheDocument();
    expect(onDone).toHaveBeenCalled();
  });

  it("stays open and shows the error when the change fails", async () => {
    mockMutation(useBulkSetDeviceType, vi.fn().mockRejectedValue(new Error("more than 500 hosts match")));
    const onDone = vi.fn();
    render(
      <ToastProvider>
        <BulkDeviceTypeDialog scope={{ filters: {} }} count={900} onClose={vi.fn()} onDone={onDone} />
      </ToastProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Apply to 900 hosts" }));
    expect(await screen.findByText("more than 500 hosts match")).toBeInTheDocument();
    expect(onDone).not.toHaveBeenCalled();
  });
});

describe("BulkOSDialog", () => {
  beforeEach(() => vi.clearAllMocks());

  it("sets a manual OS on the hosts", async () => {
    const mutateAsync = mockMutation(useBulkSetHostOS, vi.fn().mockResolvedValue({ updated: 2 }));
    render(
      <ToastProvider>
        <BulkOSDialog scope={ids} count={2} onClose={vi.fn()} onDone={vi.fn()} />
      </ToastProvider>,
    );
    expect(screen.queryByRole("textbox", { name: "Name" })).not.toBeInTheDocument();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Family" }), "Embedded");
    const name = screen.getByRole<HTMLInputElement>("textbox", { name: "Name" });
    const apply = screen.getByRole("button", { name: "Apply to 2 hosts" });
    fireEvent.change(name, { target: { value: "😀".repeat(121) } });
    expect(name.value).toBe("😀".repeat(121));
    expect(screen.getByRole("alert")).toHaveTextContent("121 of 120 characters");
    expect(apply).toBeDisabled();
    fireEvent.change(name, { target: { value: "😀".repeat(120) } });
    expect(apply).toBeEnabled();
    await userEvent.clear(name);
    await userEvent.type(screen.getByRole("textbox", { name: "Name" }), "Shelly ");
    await userEvent.click(screen.getByRole("button", { name: "Apply to 2 hosts" }));
    expect(mutateAsync).toHaveBeenCalledWith({
      scope: ids,
      os: { family: "Embedded", name: "Shelly", version: "" },
    });
    expect(await screen.findByText("OS set on 2 hosts.")).toBeInTheDocument();
  });

  it("sets firmware without a family", async () => {
    const mutateAsync = mockMutation(useBulkSetHostOS, vi.fn().mockResolvedValue({ updated: 2 }));
    render(<ToastProvider><BulkOSDialog scope={ids} count={2} onClose={vi.fn()} onDone={vi.fn()} /></ToastProvider>);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Family" }), "firmware");
    const apply = screen.getByRole("button", { name: "Apply to 2 hosts" });
    expect(apply).toBeDisabled();
    await userEvent.type(screen.getByRole("textbox", { name: "Name" }), "DSM");
    await userEvent.click(apply);
    expect(mutateAsync).toHaveBeenCalledWith({ scope: ids, os: { name: "DSM", version: "" } });
  });

  it("restores the detected OS with automatic", async () => {
    const mutateAsync = mockMutation(useBulkSetHostOS, vi.fn().mockResolvedValue({ updated: 1 }));
    render(
      <ToastProvider>
        <BulkOSDialog scope={{ hostIds: ["a"] }} count={1} onClose={vi.fn()} onDone={vi.fn()} />
      </ToastProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Apply to 1 host" }));
    expect(mutateAsync).toHaveBeenCalledWith({ scope: { hostIds: ["a"] }, os: "automatic" });
    expect(await screen.findByText("Detected OS restored on 1 host.")).toBeInTheDocument();
  });
});

describe("ReclassifyAllDialog", () => {
  beforeEach(() => vi.clearAllMocks());

  it("starts a run for the filter and closes", async () => {
    const mutateAsync = mockMutation(useReclassifyAllDeviceTypes, vi.fn().mockResolvedValue({ queued: 12 }));
    const onClose = vi.fn();
    render(
      <ToastProvider>
        <ReclassifyAllDialog filters={{ device_type: "camera" }} count={14} onClose={onClose} />
      </ToastProvider>,
    );
    expect(screen.getByText(/the 14 addresses matching the current filter/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Reclassify" }));
    expect(mutateAsync).toHaveBeenCalledWith({ device_type: "camera" });
    expect(await screen.findByText("Reclassifying 12 addresses in the background.")).toBeInTheDocument();
    expect(onClose).toHaveBeenCalled();
  });

  it("says when no host is left to reclassify", async () => {
    mockMutation(useReclassifyAllDeviceTypes, vi.fn().mockResolvedValue({ queued: 0 }));
    render(
      <ToastProvider>
        <ReclassifyAllDialog filters={{}} count={3} onClose={vi.fn()} />
      </ToastProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Reclassify" }));
    expect(await screen.findByText("No host with an inferred device type matches.")).toBeInTheDocument();
  });

  it("keeps the dialog open when a run is already in progress", async () => {
    mockMutation(useReclassifyAllDeviceTypes, vi.fn().mockRejectedValue(new Error("a run is already in progress")));
    const onClose = vi.fn();
    render(
      <ToastProvider>
        <ReclassifyAllDialog filters={{}} count={3} onClose={onClose} />
      </ToastProvider>,
    );
    await userEvent.click(screen.getByRole("button", { name: "Reclassify" }));
    expect(await screen.findByText("a run is already in progress")).toBeInTheDocument();
    expect(onClose).not.toHaveBeenCalled();
  });
});
