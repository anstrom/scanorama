import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { AddExclusionModal } from "./add-exclusion-modal";

const mockCreateGlobal = vi.fn();
const toastSuccess = vi.fn();
const toastError = vi.fn();

vi.mock("../api/hooks/use-networks", () => ({
  useCreateGlobalExclusion: () => ({
    mutateAsync: mockCreateGlobal,
    isPending: false,
  }),
  useCreateNetworkExclusion: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("./toast-provider", () => ({
  useToast: () => ({ toast: { success: toastSuccess, error: toastError } }),
}));

describe("AddExclusionModal", () => {
  const onClose = vi.fn();

  beforeEach(() => vi.clearAllMocks());

  async function submit(cidr: string) {
    render(<AddExclusionModal onClose={onClose} />);
    await userEvent.type(screen.getByLabelText("CIDR block"), cidr);
    await userEvent.click(
      screen.getByRole("button", { name: "Add exclusion" }),
    );
  }

  it("shows a duplicate conflict once, inline, and stays open", async () => {
    mockCreateGlobal.mockRejectedValue(
      new Error("192.0.2.0/24 is already excluded"),
    );

    await submit("192.0.2.0/24");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "192.0.2.0/24 is already excluded",
    );
    expect(toastError).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it("toasts a failure that arrives after the dialog was closed", async () => {
    let reject!: (err: Error) => void;
    mockCreateGlobal.mockReturnValue(
      new Promise((_resolve, rej) => {
        reject = rej;
      }),
    );
    const { unmount } = render(<AddExclusionModal onClose={onClose} />);
    await userEvent.type(screen.getByLabelText("CIDR block"), "192.0.2.0/24");
    await userEvent.click(
      screen.getByRole("button", { name: "Add exclusion" }),
    );

    unmount();
    reject(new Error("192.0.2.0/24 is already excluded"));

    await waitFor(() =>
      expect(toastError).toHaveBeenCalledWith(
        "192.0.2.0/24 is already excluded",
      ),
    );
  });

  it("closes with a success toast on 201", async () => {
    mockCreateGlobal.mockResolvedValue({});

    await submit("192.0.2.0/24");

    expect(toastSuccess).toHaveBeenCalledWith("Exclusion added");
    expect(onClose).toHaveBeenCalled();
  });
});
