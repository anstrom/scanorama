import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ProfileFormModal } from "./profile-form-modal";

const createAsync = vi.fn();
const updateAsync = vi.fn();

vi.mock("../api/hooks/use-profiles", () => ({
  useCreateProfile: () => ({ mutateAsync: createAsync, isPending: false }),
  useUpdateProfile: () => ({ mutateAsync: updateAsync, isPending: false }),
}));

vi.mock("./toast-provider", () => ({
  useToast: () => ({
    toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
  }),
}));

describe("ProfileFormModal UDP option", () => {
  beforeEach(() => {
    createAsync.mockReset().mockResolvedValue({});
    updateAsync.mockReset().mockResolvedValue({});
  });

  it("sends udp_scan true on create for a SYN scan with Include UDP checked", async () => {
    const user = userEvent.setup();
    render(<ProfileFormModal mode="create" onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Name"), "Both");
    await user.selectOptions(screen.getByLabelText("Select scan type"), "syn");
    await user.click(screen.getByLabelText(/Include UDP/));
    await user.click(screen.getByRole("button", { name: "Create profile" }));

    expect(createAsync.mock.calls[0][0]).toMatchObject({
      name: "Both",
      scan_type: "syn",
      udp_scan: true,
    });
  });

  it("sends udp_scan false by default", async () => {
    const user = userEvent.setup();
    render(<ProfileFormModal mode="create" onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Name"), "TCP only");
    await user.click(screen.getByRole("button", { name: "Create profile" }));

    expect(createAsync.mock.calls[0][0].udp_scan).toBe(false);
  });

  it("disables the checkbox with an explanation for a Connect scan", () => {
    render(<ProfileFormModal mode="create" onClose={vi.fn()} />);
    const box = screen.getByLabelText(/Include UDP/) as HTMLInputElement;
    expect(box).toBeDisabled();
    expect(screen.getByText(/not available with a Connect scan/)).toBeInTheDocument();
  });

  it("clears udp_scan when switching a ticked profile to Connect", async () => {
    const user = userEvent.setup();
    render(
      <ProfileFormModal
        mode="edit"
        initial={{ id: "p1", name: "Both", scan_type: "syn", udp_scan: true }}
        onClose={vi.fn()}
      />,
    );
    await user.selectOptions(screen.getByLabelText("Select scan type"), "connect");
    await user.click(screen.getByRole("button", { name: "Save changes" }));
    expect(updateAsync.mock.calls[0][0].body.udp_scan).toBe(false);
  });

  it("warns about the slow top-1000 UDP scan until U: ports are given", async () => {
    const user = userEvent.setup();
    render(
      <ProfileFormModal
        mode="edit"
        initial={{ id: "p1", name: "Both", scan_type: "syn", udp_scan: true }}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByText(/top 1000 UDP ports/)).toBeInTheDocument();
    await user.type(screen.getByLabelText(/Ports/), "T:80,U:53");
    expect(screen.queryByText(/top 1000 UDP ports/)).not.toBeInTheDocument();
  });

  it("preloads udp_scan when editing and round-trips it", async () => {
    const user = userEvent.setup();
    render(
      <ProfileFormModal
        mode="edit"
        initial={{ id: "p1", name: "Both", scan_type: "syn", udp_scan: true }}
        onClose={vi.fn()}
      />,
    );

    expect((screen.getByLabelText(/Include UDP/) as HTMLInputElement).checked).toBe(true);
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    expect(updateAsync).toHaveBeenCalledWith({
      id: "p1",
      body: expect.objectContaining({ scan_type: "syn", udp_scan: true }),
    });
  });
});

describe("ProfileFormModal cleared fields", () => {
  beforeEach(() => {
    createAsync.mockReset().mockResolvedValue({});
    updateAsync.mockReset().mockResolvedValue({});
  });

  it("sends empty strings on edit so the stored values are cleared", async () => {
    const user = userEvent.setup();
    render(
      <ProfileFormModal
        mode="edit"
        initial={{ id: "p1", name: "Web", ports: "80,443", description: "old" }}
        onClose={vi.fn()}
      />,
    );
    await user.clear(screen.getByLabelText(/Ports/));
    await user.clear(screen.getByLabelText(/Description/));
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    expect(updateAsync.mock.calls[0][0].body).toMatchObject({ ports: "", description: "" });
  });

  it("leaves empty fields out on create", async () => {
    const user = userEvent.setup();
    render(<ProfileFormModal mode="create" onClose={vi.fn()} />);
    await user.type(screen.getByLabelText("Name"), "Bare");
    await user.click(screen.getByRole("button", { name: "Create profile" }));

    const body = createAsync.mock.calls[0][0];
    expect(body.ports).toBeUndefined();
    expect(body.description).toBeUndefined();
  });
});

describe("ProfileFormModal OS families", () => {
  beforeEach(() => {
    createAsync.mockReset().mockResolvedValue({});
    updateAsync.mockReset().mockResolvedValue({});
  });

  it("sends the ticked families on create", async () => {
    const user = userEvent.setup();
    render(<ProfileFormModal mode="create" onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Name"), "Mine");
    await user.click(screen.getByRole("checkbox", { name: "Embedded" }));
    await user.click(screen.getByRole("button", { name: "Create profile" }));

    expect(createAsync.mock.calls[0][0].os_family).toEqual(["Embedded"]);
  });

  it("sends an empty list on edit when the last family is unticked", async () => {
    const user = userEvent.setup();
    render(
      <ProfileFormModal
        mode="edit"
        initial={{ id: "p1", name: "Mine", os_family: ["Linux"] }}
        onClose={vi.fn()}
      />,
    );

    const linux = screen.getByRole("checkbox", { name: "Linux" });
    expect(linux).toBeChecked();
    await user.click(linux);
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    expect(updateAsync.mock.calls[0][0].body.os_family).toEqual([]);
  });
});

describe("ProfileFormModal name length", () => {
  const name = () => screen.getByLabelText<HTMLInputElement>("Name");

  it.each(["😀", "界"])("blocks creating a name over 100 of %s", (char) => {
    render(<ProfileFormModal mode="create" onClose={vi.fn()} />);
    const create = screen.getByRole("button", { name: "Create profile" });

    fireEvent.change(name(), { target: { value: char.repeat(100) } });
    expect(create).toBeEnabled();
    fireEvent.change(name(), { target: { value: char.repeat(101) } });
    expect(name().value).toBe(char.repeat(101));
    expect(screen.getByRole("alert")).toHaveTextContent("101 of 100 characters");
    expect(create).toBeDisabled();
  });

  it("allows 255 characters when renaming", () => {
    render(<ProfileFormModal mode="edit" initial={{ id: "p1", name: "Old" }} onClose={vi.fn()} />);
    const save = screen.getByRole("button", { name: "Save changes" });

    fireEvent.change(name(), { target: { value: "界".repeat(255) } });
    expect(save).toBeEnabled();
    fireEvent.change(name(), { target: { value: "界".repeat(256) } });
    expect(screen.getByRole("alert")).toHaveTextContent("256 of 255 characters");
    expect(save).toBeDisabled();
  });
});
