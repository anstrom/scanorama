import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/errors";
import { useKeyboardShortcuts } from "../../hooks/use-keyboard-shortcuts";
import { renderWithRouter } from "../../test/utils";
import { HostName } from "./host-name";

const { can, rename, update } = vi.hoisted(() => ({ can: vi.fn(), rename: vi.fn(), update: vi.fn() }));
vi.mock("../../lib/permissions", () => ({ useCan: can }));
vi.mock("../../api/hooks/use-hosts", () => ({
  useUpdateCustomName: () => ({ mutateAsync: rename }),
  useUpdateHost: () => ({ mutateAsync: update }),
}));

const host = { id: "h1", ip_address: "192.0.2.10" };
const override = { ...host, custom_name: "Studio", display_name: "Studio", display_name_source: "custom" as const };

beforeEach(() => {
  vi.resetAllMocks();
  can.mockReturnValue(true);
});

it.each([
  [host, "PUT", "/hosts/h1"],
  [override, "PATCH", "/hosts/h1/custom-name"],
] as const)("checks the permission for the field shown on %o", (data, method, path) => {
  can.mockImplementation((verb, endpoint) => verb !== method || endpoint !== path);
  render(<HostName host={data} header />);
  expect(screen.queryByRole("button")).toBeNull();
  expect(screen.getByRole("heading")).toHaveTextContent(method === "PUT" ? host.ip_address : "Studio");
});

it("edits an unnamed host without copying the address to its hostname", async () => {
  render(<HostName host={host} header />);
  expect(screen.getByRole("heading")).toHaveTextContent(host.ip_address);
  await userEvent.click(screen.getByRole("button", { name: "Edit host name" }));
  expect(screen.getByRole("textbox")).toHaveValue("");
  await userEvent.type(screen.getByRole("textbox"), "printer{Enter}");
  expect(update).toHaveBeenCalledWith({ hostId: host.id, body: { hostname: "printer" } });
  expect(rename).not.toHaveBeenCalled();
});

it("clears the winning custom name without changing the hostname and follows the new display name", async () => {
  const { rerender } = render(<HostName host={{ ...override, hostname: "printer" }} header />);
  await userEvent.click(screen.getByRole("button", { name: "Edit host name" }));
  const input = screen.getByRole("textbox", { name: "Custom name" });
  expect(input).toHaveValue("Studio");
  await userEvent.clear(input);
  await userEvent.keyboard("{Enter}");
  expect(rename).toHaveBeenCalledWith({ hostId: host.id, customName: null });
  expect(update).not.toHaveBeenCalled();
  rerender(<HostName host={{ ...host, display_name: "printer", hostname: "printer" }} header />);
  expect(screen.getByRole("heading")).toHaveTextContent("printer");
  await userEvent.click(screen.getByRole("button", { name: "Edit host name" }));
  await userEvent.clear(screen.getByRole("textbox", { name: "Hostname" }));
  await userEvent.keyboard("{Enter}");
  expect(update).toHaveBeenCalledWith({ hostId: host.id, body: { hostname: "" } });
});

it("keeps a refused draft and its original field when the winning name changes", async () => {
  rename.mockRejectedValueOnce(new ApiError(409, { message: "Changed" }));
  const { rerender } = render(<HostName host={override} header />);
  await userEvent.click(screen.getByRole("button", { name: "Edit host name" }));
  await userEvent.type(screen.getByRole("textbox"), " 2{Enter}");
  rerender(<HostName host={host} header />);
  expect(screen.getByRole("alert")).toHaveTextContent(/changed since you started editing/);
  expect(screen.getByRole("textbox", { name: "Custom name" })).toHaveValue("Studio 2");
  await userEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(rename).toHaveBeenLastCalledWith({ hostId: host.id, customName: "Studio 2" });
  expect(update).not.toHaveBeenCalled();
});

describe("HostName custom name length", () => {
  const input = () => screen.getByRole<HTMLInputElement>("textbox", { name: "Custom name" });
  const save = () => screen.getByRole("button", { name: "Save" });

  beforeEach(() => {
    can.mockReturnValue(true);
    render(<HostName host={{ id: "h1", ip_address: "192.0.2.10" }} />);
    fireEvent.click(screen.getByRole("button", { name: "Edit custom name" }));
  });

  it("keeps exactly what was pasted and reports the overflow", async () => {
    const user = userEvent.setup();
    const before = "x".repeat(251);
    fireEvent.change(input(), { target: { value: `${before}cde` } });
    await user.click(input());
    input().setSelectionRange(before.length, before.length);
    await user.paste("cX");

    expect(input().value).toBe(`${before}cXcde`);
    expect(input().selectionStart).toBe(before.length + 2);
    expect(screen.getByRole("alert")).toHaveTextContent("256 of 255 characters");
    expect(save()).toBeDisabled();
  });

  it.each(["😀", "界"])("accepts 255 of %s", (char) => {
    fireEvent.change(input(), { target: { value: char.repeat(255) } });
    expect(input().value).toBe(char.repeat(255));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(save()).toBeEnabled();
  });
});

describe("HostName custom name draft and the global shortcuts", () => {
  function Page() {
    useKeyboardShortcuts();
    return <HostName host={{ ...host, custom_name: "router" }} header />;
  }
  const input = () => screen.getByRole("textbox", { name: "Custom name" });
  const search = vi.fn();

  beforeEach(async () => {
    search.mockClear();
    can.mockReturnValue(true);
    document.addEventListener("search-requested", search);
    await renderWithRouter(<Page />);
    await userEvent.click(screen.getByRole("button", { name: "Edit host name" }));
  });
  afterEach(() => document.removeEventListener("search-requested", search));

  it.each([
    ["changed", "router-2"],
    ["over its limit", "x".repeat(256)],
  ])("holds the shortcuts back while the name is %s", async (_name, value) => {
    const user = userEvent.setup();
    await user.click(input());
    fireEvent.change(input(), { target: { value } });

    await user.keyboard("{Control>}k{/Control}{Meta>}k{/Meta}");
    act(() => screen.getByRole("button", { name: "Cancel" }).focus());
    await user.keyboard("{Control>}k{/Control}");

    expect(search).not.toHaveBeenCalled();
    expect(input()).toHaveValue(value);
  });

  // Saving trims the name, so whitespace at the ends changes nothing.
  it.each(["router", "  router  "])("opens search from a name that is unchanged (%j)", async (value) => {
    const user = userEvent.setup();
    await user.click(input());
    fireEvent.change(input(), { target: { value } });

    await user.keyboard("{Control>}k{/Control}");

    expect(search).toHaveBeenCalledTimes(1);
  });
});
