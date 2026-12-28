import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { ToastProvider } from "./toast-provider";
import { OSEditor } from "./os-editor";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { useKeyboardShortcuts } from "../hooks/use-keyboard-shortcuts";
import { renderWithRouter } from "../test/utils";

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

  it.each([
    ["Name", 120],
    ["Version", 100],
  ])("blocks saving a %s over %i characters and keeps what was typed", async (label, max) => {
    setup();
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    const input = screen.getByRole<HTMLInputElement>("textbox", { name: label });
    const save = screen.getByRole("button", { name: "Save" });

    fireEvent.change(input, { target: { value: "😀".repeat(max) } });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(save).toBeEnabled();

    fireEvent.change(input, { target: { value: "界".repeat(max + 1) } });
    expect(input.value).toBe("界".repeat(max + 1));
    expect(screen.getByRole("alert")).toHaveTextContent(`${max + 1} of ${max} characters`);
    expect(save).toBeDisabled();
  });

  it("marks the form as holding a draft only while it differs from the host", async () => {
    setup();
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    const form = screen.getByRole("form", { name: "Edit OS" });
    const name = screen.getByRole("textbox", { name: "Name" });
    expect(form).not.toHaveAttribute("data-unsaved-draft");

    await userEvent.type(name, "x");
    expect(form).toHaveAttribute("data-unsaved-draft");

    await userEvent.type(name, "{Backspace}");
    expect(form).not.toHaveAttribute("data-unsaved-draft");
  });

  // Saving trims the name and version, so whitespace at the ends changes nothing.
  it("holds no draft when only whitespace was added around a value", async () => {
    setup();
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));

    await userEvent.type(screen.getByRole("textbox", { name: "Name" }), "  ");
    await userEvent.type(screen.getByRole("textbox", { name: "Version" }), "  ");

    expect(screen.getByRole("form", { name: "Edit OS" })).not.toHaveAttribute("data-unsaved-draft");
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
  const checkbox = () => screen.queryByRole("checkbox", { name: "OS confirmed" });
  const button = () => screen.queryByRole("button", { name: "Confirm OS" });
  const confirmed = {
    source: "confirmed",
    confidence: null,
    detected: { family: "Linux", name: "Linux 5.4", confidence: 93 },
  };

  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("confirms the detected OS with the button", async () => {
    const mutateAsync = setup();
    renderEditor({ version: "5.X" });
    expect(checkbox()).not.toBeInTheDocument();
    await userEvent.click(button()!);
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { confirm: true, family: "Linux", name: "Linux 5.4", version: "5.X" },
    });
    expect(await screen.findByText("OS confirmed.")).toBeInTheDocument();
  });

  it("shows a confirmed OS as a ticked box without the button, not as set manually", () => {
    setup();
    renderEditor(confirmed);
    expect(checkbox()).toBeChecked();
    expect(button()).not.toBeInTheDocument();
    expect(screen.queryByText("set manually")).not.toBeInTheDocument();
    expect(screen.queryByText(/nmap guessed/)).not.toBeInTheDocument();
  });

  it("hands the OS back to detection when the tick is cleared", async () => {
    const mutateAsync = setup();
    renderEditor(confirmed);
    await userEvent.click(checkbox()!);
    expect(mutateAsync).toHaveBeenCalledWith({ hostId: "h1", os: "automatic" });
    expect(await screen.findByText("OS is detected automatically again.")).toBeInTheDocument();
  });

  it("shows a later nmap guess that differs from the confirmed OS", () => {
    setup();
    renderEditor({ ...confirmed, detected: { family: "Embedded", name: "Xbox", confidence: 90 } });
    expect(screen.getByText("nmap guessed: Xbox (Embedded, 90%)")).toBeInTheDocument();
  });

  it.each([
    ["a manual OS", { source: "manual" }],
    ["no OS", { family: undefined, name: undefined }],
    ["an empty family", { family: "" }],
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

  it("is not offered while editing", async () => {
    setup();
    renderEditor();
    await userEvent.click(screen.getByRole("button", { name: /edit os/i }));
    expect(button()).not.toBeInTheDocument();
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

describe("OSEditor with a draft over its limit and the global shortcuts", () => {
  function Page() {
    const { showHelp } = useKeyboardShortcuts();
    return (
      <>
        {showHelp && <p>help overlay</p>}
        <OSEditor hostId="h1" family="Linux" name="Linux 5.4" confidence={93} />
      </>
    );
  }
  const search = vi.fn();
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
    document.addEventListener("search-requested", search);
  });
  afterEach(() => document.removeEventListener("search-requested", search));

  // Saving is blocked, so the text is still unsaved and must not be lost.
  it.each([
    ["Name", 120],
    ["Version", 100],
  ])("keeps the draft and holds the shortcuts back (%s over %i)", async (label, max) => {
    const mutateAsync = setup();
    const user = userEvent.setup();
    await renderWithRouter(<Page />);
    await user.click(screen.getByRole("button", { name: /edit os/i }));
    const input = screen.getByRole("textbox", { name: label });
    await user.click(input);
    fireEvent.change(input, { target: { value: "x".repeat(max + 1) } });

    await user.keyboard("{Enter}{Control>}k{/Control}{Meta>}k{/Meta}");
    act(() => screen.getByRole("button", { name: "Cancel" }).focus());
    await user.keyboard("?{Control>}k{/Control}");

    expect(screen.getByRole("form", { name: "Edit OS" })).toHaveAttribute("data-unsaved-draft");
    expect(screen.queryByText("help overlay")).not.toBeInTheDocument();
    expect(search).not.toHaveBeenCalled();
    expect(mutateAsync).not.toHaveBeenCalled();
    expect(input).toHaveValue("x".repeat(max + 1));
  });
});

describe("OSEditor — reason", () => {
  const manual = { ...stua, reason: "It is the living room Apple TV" };
  const field = () => screen.getByRole("textbox", { name: /reason/i });
  const save = () => screen.getByRole("button", { name: "Save" });
  const edit = () => userEvent.click(screen.getByRole("button", { name: /edit os/i }));

  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
  });

  it("sends a typed reason with a new manual OS", async () => {
    const mutateAsync = setup();
    renderEditor();
    await edit();
    await userEvent.type(field(), " Seen on site ");
    await userEvent.click(save());
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { family: "Linux", name: "Linux 5.4", version: "", reason: "Seen on site" },
    });
  });

  it("keeps the stored reason when other fields are edited", async () => {
    const mutateAsync = setup();
    renderEditor(manual);
    expect(screen.getByText("Reason: It is the living room Apple TV")).toBeInTheDocument();
    await edit();
    await userEvent.type(screen.getByRole("textbox", { name: "Version" }), ".4");
    await userEvent.click(save());
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { family: "iOS", name: "Apple tvOS", version: "17.4", reason: manual.reason },
    });
  });

  it("removes the reason when the field is emptied", async () => {
    const mutateAsync = setup();
    renderEditor(manual);
    await edit();
    await userEvent.clear(field());
    expect(screen.getByRole("form", { name: "Edit OS" })).toHaveAttribute("data-unsaved-draft");
    await userEvent.click(save());
    expect(mutateAsync).toHaveBeenCalledWith({
      hostId: "h1",
      os: { family: "iOS", name: "Apple tvOS", version: "17" },
    });
  });

  it("blocks saving a reason over the limit", async () => {
    setup();
    renderEditor({ ...manual, reason: "x".repeat(501) });
    await edit();
    expect(screen.getByRole("alert")).toHaveTextContent("501 of 500");
    expect(save()).toBeDisabled();
  });

  it("shows a read-only user the reason without editing", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    setup();
    renderEditor(manual);
    expect(screen.getByText("Reason: It is the living room Apple TV")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /edit os/i })).not.toBeInTheDocument();
  });
});
