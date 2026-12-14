import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ToastProvider } from "./toast-provider";
import { DeviceTypeEditor } from "./device-type-editor";

vi.mock("../api/hooks/use-hosts", () => ({
  useSetDeviceType: vi.fn(),
}));

import { useSetDeviceType } from "../api/hooks/use-hosts";
const mockUseSetDeviceType = vi.mocked(useSetDeviceType);

function setup(mutateAsync = vi.fn().mockResolvedValue({}), isPending = false) {
  mockUseSetDeviceType.mockReturnValue({
    mutateAsync,
    isPending,
  } as unknown as ReturnType<typeof useSetDeviceType>);
  return mutateAsync;
}

function renderEditor(props: Partial<Parameters<typeof DeviceTypeEditor>[0]> = {}) {
  return render(
    <ToastProvider>
      <DeviceTypeEditor hostId="h1" type="server" source="inferred" confidence={55} {...props} />
    </ToastProvider>,
  );
}

describe("DeviceTypeEditor", () => {
  beforeEach(() => vi.clearAllMocks());

  it("shows a manual type selected in the select", () => {
    setup();
    renderEditor({ type: "nas", source: "manual", confidence: null });
    expect(screen.getByRole("combobox", { name: /device type/i })).toHaveValue("nas");
    expect(screen.getByText("Set manually")).toBeInTheDocument();
  });

  it("shows a success toast after saving", async () => {
    const mutateAsync = setup();
    renderEditor();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: /device type/i }), "nas");
    expect(mutateAsync).toHaveBeenCalledWith({ hostId: "h1", deviceType: "nas" });
    expect(await screen.findByText("Device type set to NAS.")).toBeInTheDocument();
  });

  it("does not call the API when the value is unchanged", async () => {
    const mutateAsync = setup();
    renderEditor();
    // Already automatic: choosing Automatic again is a no-op.
    await userEvent.selectOptions(screen.getByRole("combobox", { name: /device type/i }), "");
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("shows an error toast when saving fails", async () => {
    setup(vi.fn().mockRejectedValue(new Error("unknown device_type")));
    renderEditor();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: /device type/i }), "camera");
    expect(await screen.findByText(/unknown device_type|Failed to update device type/)).toBeInTheDocument();
  });

  it("disables the select while saving", () => {
    setup(vi.fn(), true);
    renderEditor();
    expect(screen.getByRole("combobox", { name: /device type/i })).toBeDisabled();
  });
});
