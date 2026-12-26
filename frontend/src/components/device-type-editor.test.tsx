import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ToastProvider } from "./toast-provider";
import { DeviceTypeEditor } from "./device-type-editor";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";

vi.mock("../api/hooks/use-hosts", () => ({
  useSetDeviceType: vi.fn(),
  useReclassifyDeviceType: vi.fn(),
}));

import { useReclassifyDeviceType, useSetDeviceType } from "../api/hooks/use-hosts";
const mockUseSetDeviceType = vi.mocked(useSetDeviceType);
const mockUseReclassify = vi.mocked(useReclassifyDeviceType);

function setup(
  mutateAsync = vi.fn().mockResolvedValue({}),
  isPending = false,
  reclassify = vi.fn().mockResolvedValue({ device_type: "tv_media" }),
) {
  mockUseSetDeviceType.mockReturnValue({
    mutateAsync,
    isPending,
  } as unknown as ReturnType<typeof useSetDeviceType>);
  mockUseReclassify.mockReturnValue({
    mutateAsync: reclassify,
    isPending: false,
  } as unknown as ReturnType<typeof useReclassifyDeviceType>);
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
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("shows a manual type selected in the select", () => {
    setup();
    renderEditor({ type: "nas", source: "manual", confidence: null });
    expect(screen.getByRole("combobox", { name: /device type/i })).toHaveValue("nas");
    expect(screen.getByText("Set manually")).toBeInTheDocument();
  });

  it("lists the evidence behind an inferred type", () => {
    setup();
    renderEditor({
      type: "router",
      source: "inferred",
      confidence: 70,
      evidence: [
        { source: "hostname", detail: "gw-D8E7", points: 40 },
        { source: "os_guess", detail: "OpenWrt Kamikaze 7.09 (Linux 2.6.22) (96%)", points: 30 },
      ],
    });
    const list = screen.getByRole("list", { name: /device type evidence/i });
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent("from hostname: gw-D8E7");
    expect(items[0]).toHaveTextContent("+40");
    expect(items[1]).toHaveTextContent("from OS guess: OpenWrt Kamikaze 7.09 (Linux 2.6.22) (96%)");
  });

  it("labels HTTP title evidence", () => {
    setup();
    renderEditor({
      type: "tv_media",
      source: "inferred",
      confidence: 50,
      evidence: [{ source: "http_title", detail: "Devialet", points: 50 }],
    });
    const list = screen.getByRole("list", { name: /device type evidence/i });
    expect(within(list).getByRole("listitem")).toHaveTextContent("from web page title: Devialet");
  });

  it("labels OpenWrt evidence", () => {
    setup();
    renderEditor({
      type: "access_point",
      source: "inferred",
      confidence: 75,
      evidence: [{ source: "openwrt", detail: "OpenWrt without DNS/DHCP", points: 45 }],
    });
    const list = screen.getByRole("list", { name: /device type evidence/i });
    expect(within(list).getByRole("listitem")).toHaveTextContent("from OpenWrt: OpenWrt without DNS/DHCP");
  });

  it("shows no evidence for a manual type", () => {
    setup();
    renderEditor({
      type: "nas",
      source: "manual",
      confidence: null,
      evidence: [{ source: "vendor", detail: "Synology", points: 50 }],
    });
    expect(screen.queryByRole("list", { name: /device type evidence/i })).not.toBeInTheDocument();
  });

  it("shows no evidence list when there is none", () => {
    setup();
    renderEditor({ type: "unknown", source: "inferred", confidence: 0, evidence: undefined });
    expect(screen.queryByRole("list", { name: /device type evidence/i })).not.toBeInTheDocument();
  });

  it("shows a success toast after saving", async () => {
    const mutateAsync = setup();
    renderEditor();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: /device type/i }), "nas");
    expect(mutateAsync).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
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
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/unknown device_type|Failed to update device type/)).toBeInTheDocument();
  });

  it("disables the select while saving", () => {
    setup(vi.fn(), true);
    renderEditor();
    expect(screen.getByRole("combobox", { name: /device type/i })).toBeDisabled();
  });

  it("reclassifies an inferred type on demand", async () => {
    const reclassify = vi.fn().mockResolvedValue({ device_type: "tv_media" });
    setup(undefined, false, reclassify);
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /reclassify/i }));
    expect(reclassify).toHaveBeenCalledWith("h1");
    expect(await screen.findByText(/Reclassified: TV \/ media/i)).toBeInTheDocument();
  });

  it("shows an error toast when reclassifying fails", async () => {
    setup(undefined, false, vi.fn().mockRejectedValue(new Error("boom")));
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /reclassify/i }));
    expect(await screen.findByText("boom")).toBeInTheDocument();
  });

  it("offers no reclassify for a manual type", () => {
    setup();
    renderEditor({ type: "nas", source: "manual", confidence: null });
    expect(screen.queryByRole("button", { name: /reclassify/i })).not.toBeInTheDocument();
  });
});

describe("DeviceTypeEditor — roles", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it.each(["readonly", "operator"] as const)(
    "shows a %s the type without the select or reclassify",
    (role) => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
      setup();
      renderEditor();
      expect(screen.getByText("Server")).toBeInTheDocument();
      expect(screen.queryByRole("combobox", { name: /device type/i })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /reclassify/i })).not.toBeInTheDocument();
    },
  );

  it("shows an admin the select and reclassify", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    setup();
    renderEditor();
    expect(screen.getByRole("combobox", { name: /device type/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /reclassify/i })).toBeInTheDocument();
  });
});

describe("DeviceTypeEditor — confirm", () => {
  const checkbox = () => screen.queryByRole("checkbox", { name: "Device type confirmed" });
  const button = () => screen.queryByRole("button", { name: "Confirm Device type" });
  const confirmed = { source: "confirmed", confidence: null };

  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("confirms the inferred type with the button", async () => {
    const mutateAsync = setup();
    renderEditor();
    expect(checkbox()).not.toBeInTheDocument();
    await userEvent.click(button()!);
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      deviceType: "server",
      confirm: true,
    });
    expect(await screen.findByText("Device type confirmed as Server.")).toBeInTheDocument();
  });

  it("shows a confirmed type as a ticked box without the button, with its evidence, not as set manually", () => {
    setup();
    renderEditor({
      ...confirmed,
      evidence: [{ source: "vendor", detail: "Dell", points: 55 }],
    });
    expect(checkbox()).toBeChecked();
    expect(button()).not.toBeInTheDocument();
    expect(screen.getByText("Detected automatically, confirmed")).toBeInTheDocument();
    expect(screen.queryByLabelText("set manually")).not.toBeInTheDocument();
    expect(screen.getByText("from MAC vendor: Dell")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /reclassify/i })).not.toBeInTheDocument();
  });

  it("hands the type back to the classifier when the tick is cleared", async () => {
    const mutateAsync = setup();
    renderEditor(confirmed);
    await userEvent.click(checkbox()!);
    expect(mutateAsync).toHaveBeenCalledWith({ hostId: "h1", deviceType: null });
    expect(
      await screen.findByText("Device type is detected automatically again."),
    ).toBeInTheDocument();
  });

  it.each([
    ["a manual type", { source: "manual" }],
    ["an unknown type", { type: "unknown" }],
    ["an empty type", { type: "" }],
    ["an unclassified host", { source: undefined }],
  ])("is not offered for %s", (_name, props) => {
    setup();
    renderEditor(props);
    expect(button()).not.toBeInTheDocument();
    expect(checkbox()).not.toBeInTheDocument();
  });

  it.each(["readonly", "operator"] as const)("lets a %s see but not change it", (role) => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
    setup();
    const { unmount } = renderEditor();
    expect(button()).not.toBeInTheDocument();
    unmount();
    renderEditor(confirmed);
    expect(checkbox()).toBeChecked();
    expect(checkbox()).toBeDisabled();
  });

  it("is disabled while saving", () => {
    setup(vi.fn(), true);
    const { unmount } = renderEditor();
    expect(button()).toBeDisabled();
    unmount();
    renderEditor(confirmed);
    expect(checkbox()).toBeDisabled();
  });

  it("keeps the button and shows the error when confirming fails", async () => {
    setup(vi.fn().mockRejectedValue(new Error("host is gone")));
    renderEditor();
    await userEvent.click(button()!);
    expect(await screen.findByText("host is gone")).toBeInTheDocument();
    expect(button()).toBeEnabled();
    expect(checkbox()).not.toBeInTheDocument();
  });
});

describe("DeviceTypeEditor — reason", () => {
  const manual = { type: "nas", source: "manual", confidence: null, reason: "It is a Synology" };
  const select = () => screen.getByRole("combobox", { name: /device type/i });
  const field = () => screen.getByRole("textbox", { name: /reason/i });
  const save = () => screen.getByRole("button", { name: "Save" });

  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("sends the trimmed reason with the chosen type", async () => {
    const mutateAsync = setup();
    renderEditor();
    await userEvent.selectOptions(select(), "nas");
    await userEvent.type(field(), "  It is a Synology  ");
    await userEvent.click(save());
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      deviceType: "nas",
      reason: "It is a Synology",
    });
  });

  it("keeps the stored reason when the type changes", async () => {
    const mutateAsync = setup();
    renderEditor(manual);
    await userEvent.selectOptions(select(), "server");
    expect(field()).toHaveValue("It is a Synology");
    await userEvent.click(save());
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      deviceType: "server",
      reason: "It is a Synology",
    });
  });

  it("edits the reason of a manual type", async () => {
    const mutateAsync = setup();
    renderEditor(manual);
    expect(screen.getByText("Reason: It is a Synology")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Edit reason" }));
    await userEvent.clear(field());
    await userEvent.type(field(), "Checked on site");
    await userEvent.click(save());
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      deviceType: "nas",
      reason: "Checked on site",
    });
  });

  it.each(["Cancel", "Escape"])("drops the draft on %s", async (how) => {
    const mutateAsync = setup();
    renderEditor(manual);
    await userEvent.selectOptions(select(), "server");
    if (how === "Cancel") await userEvent.click(screen.getByRole("button", { name: how }));
    else await userEvent.type(field(), "{Escape}");
    expect(select()).toHaveValue("nas");
    expect(screen.getByText("Reason: It is a Synology")).toBeInTheDocument();
    expect(mutateAsync).not.toHaveBeenCalled();
  });

  it("keeps the draft when saving fails", async () => {
    setup(vi.fn().mockRejectedValue(new Error("boom")));
    renderEditor();
    await userEvent.selectOptions(select(), "nas");
    await userEvent.type(field(), "mine");
    await userEvent.click(save());
    expect(await screen.findByText("boom")).toBeInTheDocument();
    expect(field()).toHaveValue("mine");
  });

  it("blocks saving a reason over the limit", async () => {
    setup();
    renderEditor({ ...manual, reason: "x".repeat(501) });
    await userEvent.click(screen.getByRole("button", { name: "Edit reason" }));
    expect(screen.getByRole("alert")).toHaveTextContent("501 of 500");
    expect(save()).toBeDisabled();
  });

  it.each(["readonly", "operator"] as const)("shows a %s the reason without editing", (role) => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
    setup();
    renderEditor(manual);
    expect(screen.getByText("Reason: It is a Synology")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /reason/i })).not.toBeInTheDocument();
  });

  it("marks the draft for a focused type select, not only for the form", async () => {
    setup();
    renderEditor({ type: "nas", source: "manual", confidence: null });
    const select = screen.getByRole("combobox", { name: /device type/i });
    expect(select.closest("[data-unsaved-draft]")).toBeNull();
    await userEvent.selectOptions(select, "server");
    expect(select.closest("[data-unsaved-draft]")).not.toBeNull();
  });

  it("offers no changes when read-only, so a reason it was not given is not removed", () => {
    setup();
    renderEditor({ type: "nas", source: "manual", confidence: null, readOnly: true });
    expect(screen.getByText("Set manually")).toBeInTheDocument();
    expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /reason/i })).not.toBeInTheDocument();
  });
});
