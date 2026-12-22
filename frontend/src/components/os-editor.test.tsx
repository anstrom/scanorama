import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ToastProvider } from "./toast-provider";
import { OSEditor } from "./os-editor";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";

vi.mock("../api/hooks/use-hosts", () => ({
  useSetHostOS: vi.fn(),
}));

import { useSetHostOS } from "../api/hooks/use-hosts";
const mockUseSetHostOS = vi.mocked(useSetHostOS);

function setup(mutateAsync = vi.fn().mockResolvedValue({}), isPending = false) {
  mockUseSetHostOS.mockReturnValue({
    mutateAsync,
    isPending,
  } as unknown as ReturnType<typeof useSetHostOS>);
  return mutateAsync;
}

function renderEditor(props: Partial<Parameters<typeof OSEditor>[0]> = {}) {
  return render(
    <ToastProvider>
      <OSEditor hostId="h1" family="Linux" name="Linux 5.4" confidence={93} {...props} />
    </ToastProvider>,
  );
}

const stua = {
  family: "iOS",
  name: "Apple tvOS",
  version: "17",
  source: "manual",
  confidence: null,
  detected: { family: "Embedded", name: "Microsoft Xbox 360 Dashboard", confidence: 100 },
};

describe("OSEditor", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("shows a detected OS with nmap's confidence and no manual badge", () => {
    setup();
    renderEditor();
    expect(screen.getByText("Linux")).toBeInTheDocument();
    expect(screen.getByText("Linux 5.4")).toBeInTheDocument();
    expect(screen.getByText("93%")).toBeInTheDocument();
    expect(screen.queryByText("set manually")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Automatic" })).not.toBeInTheDocument();
  });

  it("marks a manual OS and shows what nmap guessed", () => {
    setup();
    renderEditor(stua);
    expect(screen.getByText("set manually")).toBeInTheDocument();
    expect(
      screen.getByText("nmap guessed: Microsoft Xbox 360 Dashboard (Embedded, 100%)"),
    ).toBeInTheDocument();
    expect(screen.queryByText("93%")).not.toBeInTheDocument();
  });

  it("hides the nmap guess when it matches the manual OS", () => {
    setup();
    renderEditor({ ...stua, detected: { family: "iOS", name: "Apple tvOS" } });
    expect(screen.queryByText(/nmap guessed/)).not.toBeInTheDocument();
  });

  it("saves a manual OS from the form", async () => {
    const mutateAsync = setup();
    renderEditor({ family: null, name: null, confidence: null });
    await userEvent.click(screen.getByRole("button", { name: /set os/i }));
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Family" }), "iOS");
    await userEvent.type(screen.getByRole("textbox", { name: "Name" }), "Apple tvOS");
    await userEvent.type(screen.getByRole("textbox", { name: "Version" }), " 17 ");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { family: "iOS", name: "Apple tvOS", version: "17" },
    });
    expect(await screen.findByText("OS set manually.")).toBeInTheDocument();
    expect(screen.queryByRole("form", { name: "Edit OS" })).not.toBeInTheDocument();
  });

  it("prefills the form with the current OS and cancels without saving", async () => {
    const mutateAsync = setup();
    renderEditor(stua);
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    expect(screen.getByRole("combobox", { name: "Family" })).toHaveValue("iOS");
    expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("Apple tvOS");
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(mutateAsync).not.toHaveBeenCalled();
    expect(screen.getByText("set manually")).toBeInTheDocument();
  });

  it("switches a manual OS back to automatic", async () => {
    const mutateAsync = setup();
    renderEditor(stua);
    await userEvent.click(screen.getByRole("button", { name: "Automatic" }));
    expect(mutateAsync).toHaveBeenCalledWith({ hostId: "h1", os: "automatic" });
    expect(await screen.findByText("OS is detected automatically again.")).toBeInTheDocument();
  });

  it("keeps the form open and shows an error when saving fails", async () => {
    setup(vi.fn().mockRejectedValue(new Error("unknown OS family")));
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("unknown OS family")).toBeInTheDocument();
    expect(screen.getByRole("form", { name: "Edit OS" })).toBeInTheDocument();
  });

  it("focuses the family picker and cancels on Escape", async () => {
    const mutateAsync = setup();
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    expect(screen.getByRole("combobox", { name: "Family" })).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("form", { name: "Edit OS" })).not.toBeInTheDocument();
    expect(mutateAsync).not.toHaveBeenCalled();
  });
});

describe("OSEditor — roles", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it.each(["readonly", "operator"] as const)(
    "shows a %s the OS without edit controls",
    (role) => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
      setup();
      renderEditor(stua);
      expect(screen.getByText("Apple tvOS")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /edit os/i })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Automatic" })).not.toBeInTheDocument();
    },
  );

  it("shows an admin the edit controls", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    setup();
    renderEditor(stua);
    expect(screen.getByRole("button", { name: /edit os/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Automatic" })).toBeInTheDocument();
  });
});

describe("OSEditor — confirm", () => {
  const button = () => screen.queryByRole("button", { name: "Confirm OS" });

  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("saves the detected OS as confirmed by the user", async () => {
    const mutateAsync = setup();
    renderEditor({ version: "5.4" });
    await userEvent.click(button()!);
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { family: "Linux", name: "Linux 5.4", version: "5.4", reason: "Confirmed by user" },
    });
    expect(await screen.findByText("OS confirmed.")).toBeInTheDocument();
  });

  it("confirms a family without name or version", async () => {
    const mutateAsync = setup();
    renderEditor({ name: null });
    await userEvent.click(button()!);
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { family: "Linux", name: "", version: "", reason: "Confirmed by user" },
    });
  });

  it.each([
    ["a manual OS", { source: "manual" }],
    ["no OS", { family: undefined, name: undefined }],
    ["an empty family", { family: "" }],
    ["a family the API cannot store", { family: "Plan 9" }],
  ])("is not offered for %s", (_name, props) => {
    setup();
    renderEditor(props);
    expect(button()).not.toBeInTheDocument();
  });

  it("is offered for a name at the length the API accepts", () => {
    setup();
    renderEditor({ name: "x".repeat(100) });
    expect(button()).toBeInTheDocument();
  });

  it.each([
    ["name", { name: "x".repeat(101) }],
    ["version", { version: "x".repeat(101) }],
  ])("is not offered when the %s is longer than the API accepts", (_field, props) => {
    setup();
    renderEditor(props);
    expect(button()).not.toBeInTheDocument();
  });

  it.each(["readonly", "operator"] as const)("is not offered to a %s", (role) => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
    setup();
    renderEditor();
    expect(button()).not.toBeInTheDocument();
  });

  it("is not offered while editing", async () => {
    setup();
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    expect(button()).not.toBeInTheDocument();
  });

  it("is disabled while saving", () => {
    setup(vi.fn(), true);
    renderEditor();
    expect(button()).toBeDisabled();
  });

  it("shows an error toast when confirming fails", async () => {
    setup(vi.fn().mockRejectedValue(new Error("host is gone")));
    renderEditor();
    await userEvent.click(button()!);
    expect(await screen.findByText("host is gone")).toBeInTheDocument();
  });
});
