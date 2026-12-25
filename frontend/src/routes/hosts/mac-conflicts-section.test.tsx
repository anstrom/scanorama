import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { MACConflictsSection } from "./mac-conflicts-section";
import { useHostMACConflicts } from "../../api/hooks/use-host-dhcp-identity";

vi.mock("../../api/hooks/use-host-dhcp-identity", () => ({
  useHostMACConflicts: vi.fn(),
  useResolveHostMACConflict: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("../../components/toast-provider", () => ({ useToast: () => ({ toast: {} }) }));
vi.mock("../../lib/permissions", () => ({ useCan: () => true }));

function show(conflicts: { reported_mac: string }[]) {
  vi.mocked(useHostMACConflicts).mockReturnValue({ data: conflicts } as unknown as ReturnType<
    typeof useHostMACConflicts
  >);
  return render(<MACConflictsSection hostId="h" ipAddress="192.0.2.1" />);
}

describe("MACConflictsSection", () => {
  it("says that port scans leave the host unchanged while the conflict is pending", () => {
    show([{ reported_mac: "bc:24:11:00:00:01" }]);
    expect(screen.getByRole("region", { name: "MAC conflicts" })).toHaveTextContent(
      "Port scans leave it unchanged too, unless a MAC address known for this host answers them.",
    );
  });

  it("says that seeing the host again ends the conflict", () => {
    show([{ reported_mac: "bc:24:11:00:00:01" }]);
    expect(screen.getByRole("region", { name: "MAC conflicts" })).toHaveTextContent(
      "until discovery sees a MAC address known for this host here again, which ends the conflict, or until you resolve it.",
    );
  });

  it("renders nothing without a conflict", () => {
    const { container } = show([]);
    expect(container).toBeEmptyDOMElement();
  });
});
