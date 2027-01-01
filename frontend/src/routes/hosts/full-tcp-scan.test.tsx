import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { deferred } from "../../test/utils";

vi.mock("../../api/hooks/use-scans", () => ({ useCreateScan: vi.fn(), useStartScan: vi.fn() }));
vi.mock("../../lib/permissions", () => ({ useCan: vi.fn(() => true) }));
const mockToastError = vi.fn();
vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { error: mockToastError } }),
}));

import { useCreateScan, useStartScan } from "../../api/hooks/use-scans";
import { useCan } from "../../lib/permissions";
import { FullTCPScan } from "./full-tcp-scan";

const create = vi.fn();
const start = vi.fn();
const onStarted = vi.fn();
const show = () => render(<FullTCPScan hostId="host-1" address="192.0.2.20" onStarted={onStarted} />);
const button = () => screen.getByRole("button", { name: "Scan all TCP ports" });

beforeEach(() => {
  vi.resetAllMocks();
  create.mockResolvedValue({ id: "scan-1" });
  start.mockResolvedValue({});
  vi.mocked(useCreateScan).mockReturnValue({ mutateAsync: create, isPending: false } as unknown as ReturnType<typeof useCreateScan>);
  vi.mocked(useStartScan).mockReturnValue({ mutateAsync: start, isPending: false } as unknown as ReturnType<typeof useStartScan>);
});

it("starts a full TCP scan bound to the host and reports it", async () => {
  show();
  await userEvent.click(button());
  expect(create).toHaveBeenCalledWith(expect.objectContaining({
    targets: ["192.0.2.20"], target_host_ids: { "192.0.2.20": "host-1" }, profile_id: "template-full-tcp",
  }));
  expect(start).toHaveBeenCalledWith("scan-1");
  expect(onStarted).toHaveBeenCalledExactlyOnceWith("scan-1");
});

it("reports nothing once it has left the page", async () => {
  const request = deferred<unknown>();
  start.mockReturnValue(request.promise);
  const { unmount } = show();
  await userEvent.click(button());
  unmount();
  await act(async () => request.resolve({}));
  expect(start).toHaveBeenCalled();
  expect(onStarted).not.toHaveBeenCalled();
});

it.each([["created", create], ["started", start]])("shows why the scan could not be %s", async (_, step) => {
  step.mockRejectedValue(new Error("profile not found"));
  show();
  await userEvent.click(button());
  expect(mockToastError).toHaveBeenCalledWith("profile not found");
  expect(onStarted).not.toHaveBeenCalled();
});

it("is hidden from a session that may not scan", () => {
  vi.mocked(useCan).mockReturnValue(false);
  show();
  expect(screen.queryByText(/65,535/)).not.toBeInTheDocument();
});
