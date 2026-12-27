import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type {
  CurrentIdentity,
  HostIdentities,
  LifecycleFinding,
} from "../../api/hooks/use-identities";
import { createQueryWrapper, renderWithRouter } from "../../test/utils";
import { ProductsSection } from "./products-section";

const { identities, catalog, decide, decideHook, add, can, toast, legacy } =
  vi.hoisted(() => ({
    identities: vi.fn(),
    catalog: vi.fn(),
    decide: vi.fn(),
    decideHook: vi.fn(),
    add: vi.fn(),
    can: vi.fn(),
    toast: { success: vi.fn(), error: vi.fn() },
    legacy: vi.fn(),
  }));
vi.mock("../../api/hooks/use-identities", () => ({
  useHostIdentities: identities,
  useIdentityCatalog: catalog,
  useDecideIdentity: decideHook,
  useAddManualIdentity: () => ({ mutateAsync: add, isPending: false }),
}));
vi.mock("../../api/hooks/use-products", () => ({
  useProducts: () => ({ data: undefined }),
  useHostProducts: legacy,
  useSetHostProduct: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useClearHostProduct: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("../../lib/permissions", () => ({ useCan: can }));
vi.mock("../../components/toast-provider", () => ({
  ToastProvider: ({ children }: { children: React.ReactNode }) => children,
  useToast: () => ({ toast }),
}));

const route = {
  scope: "",
  host_id: "one",
  address: "192.0.2.20",
  transport: "tcp",
  port: 443,
  virtual_host: "git.example",
};
const gitlab: CurrentIdentity = {
  id: "claim-1",
  observation_id: "obs-1",
  subject: route,
  observed_at: "2026-12-26T10:00:00Z",
  source: "scan",
  product: "gitlab",
  kind: "software",
  component: "application",
  version: "17.8.2",
  state: "accepted",
  assessment: {
    status: "ended",
    end_of_life: "2025-04-17",
    cycle: "17.8",
    milestone: "maintenance-support",
    provider: "endoflife.date",
  },
};
const nginx: CurrentIdentity = {
  ...gitlab,
  id: "claim-2",
  product: "nginx",
  component: "web-server",
  version: undefined,
  state: "candidate",
  assessment: { status: "unknown", reason: "unmapped-product" },
};
const finding: LifecycleFinding = {
  id: "finding-1",
  subject: route,
  product: "gitlab",
  component: "application",
  milestone: "maintenance-support",
  state: "open",
  events: [
    { at: "2026-12-20T05:00:00Z", state: "needs-review", reason: "missing-version" },
    {
      at: "2026-12-27T05:00:00Z",
      state: "open",
      reason: "support-ended",
      version: "17.8.2",
      assessment: { status: "ended", end_of_life: "2025-04-17" },
    },
  ],
};
const confirmed = {
  id: "decision-1",
  basis_observation: "obs-1",
  product: "gitlab",
  component: "application",
  field: "identity",
  verdict: "confirmed" as const,
  actor: `operator:${"0123456789abcdef".repeat(4)}`,
  decided_at: "2026-12-26T12:00:00Z",
};

function show(data: Partial<HostIdentities>) {
  identities.mockReturnValue({
    data: { current: [], findings: [], decisions: [], history: [], ...data },
    isLoading: false,
    isError: false,
  });
}
const render = () => {
  const { Wrapper } = createQueryWrapper();
  return renderWithRouter(<Wrapper><ProductsSection hostId="one" /></Wrapper>);
};
const row = (name: RegExp) => screen.getByRole("listitem", { name });

beforeEach(() => {
  vi.clearAllMocks();
  can.mockReturnValue(true);
  decide.mockResolvedValue({});
  add.mockResolvedValue({});
  decideHook.mockReturnValue({ mutateAsync: decide, isPending: false });
  legacy.mockReturnValue({ data: undefined, isLoading: false, isError: false });
  catalog.mockReturnValue({
    data: [
      { id: "gitlab", name: "GitLab", kind: "software", vendor: "GitLab Inc." },
      { id: "nginx", name: "NGINX", kind: "software", vendor: "F5" },
      { id: "apple-iphone-6", name: "iPhone 6", kind: "hardware", vendor: "Apple", aliases: ["A1586"] },
    ],
    isLoading: false,
    isError: false,
  });
  show({ current: [gitlab, nginx] });
});

describe("states", () => {
  it("shows a skeleton while loading, and no way to add", async () => {
    identities.mockReturnValue({ data: undefined, isLoading: true, isError: false });
    await render();
    const status = screen.getByRole("status", { name: "Loading products" });
    expect(status.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add product" })).not.toBeInTheDocument();
  });

  it("reports a failed load", async () => {
    identities.mockReturnValue({ data: undefined, isLoading: false, isError: true });
    await render();
    expect(screen.getByText("Could not load products.")).toBeInTheDocument();
  });

  it("keeps the last result when a refresh fails", async () => {
    show({ current: [gitlab] });
    identities.mockReturnValue({ ...identities(), isError: true });
    await render();
    expect(row(/^GitLab/)).toBeInTheDocument();
    expect(screen.getByText(/Could not refresh/)).toBeInTheDocument();
  });

  it("says when there is no evidence, and still takes a manual product", async () => {
    show({});
    await render();
    expect(screen.getByText(/No product evidence yet/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add product" })).toBeInTheDocument();
  });

  it("falls back to IDs without a catalog", async () => {
    catalog.mockReturnValue({ data: undefined, isLoading: false, isError: true });
    await render();
    expect(row(/^gitlab/)).toBeInTheDocument();
  });
});

describe("products", () => {
  it("shows version, endpoint and ended support with its basis", async () => {
    await render();
    const item = within(row(/^GitLab/));
    expect(item.getByText("17.8.2")).toBeInTheDocument();
    expect(item.getByText(/443\/tcp · git\.example · 192\.0\.2\.20/)).toBeInTheDocument();
    expect(item.getByText(/^Support ended .*2025/)).toBeInTheDocument();
    expect(
      item.getByText("Maintenance support · release 17.8 · endoflife.date"),
    ).toBeInTheDocument();
    expect(item.getByText("Accepted")).toBeInTheDocument();
  });

  it("explains an unknown lifecycle and shows an earlier version only as history", async () => {
    show({
      current: [nginx],
      history: [
        {
          observation: { id: "obs-0", subject: route },
          claims: [{ ...nginx, observation_id: "obs-0", version: "1.26.2" }],
        },
      ],
    });
    await render();
    const item = within(row(/^NGINX/));
    expect(item.getByText("Lifecycle unknown")).toBeInTheDocument();
    expect(item.getByText(/No support schedule is mapped/)).toBeInTheDocument();
    expect(item.getByText(/Version unknown/)).toHaveTextContent(/last reported 1\.26\.2/);
  });

  it("explains a dispute", async () => {
    const reason = "identity-conflict";
    show({
      current: [
        { ...gitlab, state: "disputed", reason, assessment: { status: "unknown", reason } },
      ],
    });
    await render();
    expect(screen.getByText("Disputed")).toBeInTheDocument();
    expect(screen.getAllByText("Reports disagree on the product")).toHaveLength(1);
    expect(screen.getByText("Lifecycle unknown")).toBeInTheDocument();
  });

  it("says why a candidate has no lifecycle", async () => {
    show({
      current: [{ ...nginx, assessment: { status: "unknown", reason: "candidate" } }],
    });
    await render();
    expect(
      screen.getByText("Not assessed until the product is accepted"),
    ).toBeInTheDocument();
  });

  it("tucks away rejected and closed products, without a lifecycle", async () => {
    show({ current: [{ ...gitlab, state: "rejected" }, { ...nginx, state: "closed" }] });
    await render();
    expect(screen.getByText("No current products.")).toBeInTheDocument();
    expect(screen.queryByRole("listitem")).not.toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Rejected or no longer seen (2)" }),
    );
    expect(row(/^GitLab/)).toBeInTheDocument();
    expect(row(/^NGINX/)).toBeInTheDocument();
    expect(screen.queryByText(/Support ended/)).not.toBeInTheDocument();
  });
});

describe("findings", () => {
  it("shows open findings by their latest event and tucks away settled ones", async () => {
    show({
      findings: [finding, { ...finding, id: "finding-2", product: "nginx", state: "resolved" }],
    });
    await render();
    const open = within(screen.getByRole("list", { name: "Lifecycle findings" }));
    expect(open.getAllByRole("listitem")).toHaveLength(1);
    expect(open.getByText(/Maintenance support · Support ended · End date .*2025/)).toBeInTheDocument();
    expect(open.getByText("Open")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Settled findings (1)" }));
    expect(
      within(screen.getByRole("list", { name: "Settled findings" })).getByText("Resolved"),
    ).toBeInTheDocument();
  });

  it("copes with a finding without events", async () => {
    show({ findings: [{ ...finding, state: "needs-review", events: null }] });
    await render();
    expect(screen.getByText("Needs review")).toBeInTheDocument();
  });
});

describe("decisions", () => {
  it.each([
    ["Confirm", "confirmed"],
    ["Reject", "rejected"],
    ["Unsure", "unknown"],
  ])("%s saves the verdict for that product only", async (label, verdict) => {
    await render();
    await userEvent.click(screen.getByRole("button", { name: `${label} GitLab` }));
    expect(decide).toHaveBeenCalledExactlyOnceWith({
      basis_observation: "obs-1",
      product: "gitlab",
      component: "application",
      field: "identity",
      verdict,
      supersedes: undefined,
    });
    await waitFor(() => expect(toast.success).toHaveBeenCalled());
    expect(screen.getByRole("heading", { name: "Products" })).toHaveFocus();
  });

  it("can undo a conflicting confirmation even after its row was replaced", async () => {
    const old = { ...confirmed, product: "nginx", component: "web-server" };
    show({
      current: [{ ...nginx, observation_id: "obs-2", product: "apache", state: "disputed" }],
      history: [{ observation: { id: "obs-1", subject: route } }],
      decisions: [old],
    });
    await render();
    await userEvent.click(screen.getByRole("button", { name: /undo confirmation of nginx/i }));
    expect(decide).toHaveBeenCalledExactlyOnceWith({
      basis_observation: "obs-1",
      product: "nginx",
      component: "web-server",
      field: "identity",
      verdict: "revoked",
      supersedes: "decision-1",
    });
  });

  it.each(["confirmed", "rejected", "revoked"] as const)(
    "only offers a valid undo after merging independent decisions ending in %s",
    async (verdict) => {
      const subject = { host_id: "one", scope: "local" };
      const first = { ...confirmed, product: "ubuntu", component: "os" };
      show({
        current: [{
          ...gitlab, subject, observation_id: "fresh", product: "debian",
          kind: "os", component: "os", state: "disputed",
        }],
        history: [
          { observation: { id: "obs-1", subject: { ...subject, address: "192.0.2.1" } } },
          { observation: { id: "obs-2", subject: { ...subject, address: "192.0.2.2" } } },
        ],
        decisions: [
          first,
          { ...first, id: "decision-2", basis_observation: "obs-2", verdict },
        ],
      });
      await render();
      const buttons = screen.queryAllByRole("button", { name: /undo confirmation of ubuntu/i });
      if (verdict !== "confirmed") {
        expect(buttons).toHaveLength(0);
        return;
      }
      expect(buttons).toHaveLength(1);
      await userEvent.click(buttons[0]);
      expect(decide).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
        basis_observation: "obs-2", supersedes: "decision-2", verdict: "revoked",
      }));
    },
  );

  it("keeps revoked and unrelated confirmations out of a dispute", async () => {
    show({
      current: [{ ...gitlab, product: "runner", state: "disputed" }],
      history: [
        { observation: { id: "obs-1", subject: route } },
        { observation: { id: "other", subject: { ...route, virtual_host: "other.example" } } },
      ],
      decisions: [
        confirmed,
        { ...confirmed, id: "undo", verdict: "revoked", supersedes: confirmed.id },
        { ...confirmed, id: "other-decision", basis_observation: "other" },
      ],
    });
    await render();
    expect(screen.queryByText(/earlier confirmation/i)).not.toBeInTheDocument();
  });

  it("shows who decided and undoes or replaces it", async () => {
    show({ current: [{ ...gitlab, decision_ids: ["decision-1"] }], decisions: [confirmed] });
    await render();
    expect(screen.getByText(/Confirmed by/)).toHaveTextContent(/Confirmed by operator 01234567 /);
    expect(screen.queryByRole("button", { name: "Confirm GitLab" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Undo decision on GitLab" }));
    expect(decide).toHaveBeenLastCalledWith(
      expect.objectContaining({ verdict: "revoked", supersedes: "decision-1" }),
    );
    await userEvent.click(screen.getByRole("button", { name: "Reject GitLab" }));
    expect(decide).toHaveBeenLastCalledWith(
      expect.objectContaining({ verdict: "rejected", supersedes: "decision-1" }),
    );
  });

  it("supersedes a revoked decision without showing it as active", async () => {
    show({
      current: [gitlab],
      decisions: [
        confirmed,
        { ...confirmed, id: "decision-2", verdict: "revoked", supersedes: "decision-1" },
      ],
    });
    await render();
    expect(screen.queryByText(/^operator /)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Undo/ })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Confirm GitLab" }));
    expect(decide).toHaveBeenCalledWith(
      expect.objectContaining({ verdict: "confirmed", supersedes: "decision-2" }),
    );
  });

  it("reports a refused decision", async () => {
    decide.mockRejectedValueOnce(new Error("Already decided"));
    await render();
    await userEvent.click(screen.getByRole("button", { name: "Confirm GitLab" }));
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Already decided"));
    expect(toast.success).not.toHaveBeenCalled();
  });

  it("disables decisions while one is saving", async () => {
    decideHook.mockReturnValue({ mutateAsync: decide, isPending: true });
    await render();
    expect(screen.getByRole("button", { name: "Confirm NGINX" })).toBeDisabled();
  });

  it("offers readers no controls", async () => {
    can.mockReturnValue(false);
    await render();
    expect(row(/^GitLab/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Confirm|Reject|Unsure|Add product/ })).not.toBeInTheDocument();
    expect(can).toHaveBeenCalledWith("POST", "/hosts/one/identities/decisions");
    expect(can).toHaveBeenCalledWith("POST", "/hosts/one/identities/manual");
  });
});

describe("manual product", () => {
  async function pick(search: string, name: RegExp) {
    await render();
    await userEvent.click(screen.getByRole("button", { name: "Add product" }));
    await userEvent.type(screen.getByRole("searchbox", { name: "Search products" }), search);
    await userEvent.click(screen.getByRole("button", { name }));
  }

  it("finds a product by alias and adds it with a version", async () => {
    await pick("a1586", /iPhone 6/);
    await userEvent.type(screen.getByRole("textbox", { name: "Version (optional)" }), " 12.5 ");
    await userEvent.click(screen.getByRole("button", { name: "Add to host" }));
    expect(add).toHaveBeenCalledWith({ product: "apple-iphone-6", version: "12.5" });
    await waitFor(() =>
      expect(screen.queryByRole("form", { name: "Add product" })).not.toBeInTheDocument(),
    );
    expect(toast.success).toHaveBeenCalledWith("iPhone 6 added.");
  });

  it("leaves out an empty version and keeps the form when refused", async () => {
    add.mockRejectedValueOnce(new Error("Unknown product"));
    await pick("nginx", /NGINX F5/);
    await userEvent.click(screen.getByRole("button", { name: "Add to host" }));
    expect(add).toHaveBeenCalledWith({ product: "nginx", version: undefined });
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Unknown product"));
    expect(screen.getByRole("form", { name: "Add product" })).toBeInTheDocument();
  });

  it.each([
    [{ data: [], isLoading: false, isError: false }, "No products match."],
    [{ data: undefined, isLoading: false, isError: true }, "Could not load the product catalog."],
  ])("explains an empty search %#", async (state, text) => {
    catalog.mockReturnValue(state);
    await render();
    await userEvent.click(screen.getByRole("button", { name: "Add product" }));
    await userEvent.type(screen.getByRole("searchbox"), "x");
    expect(screen.getByText(text)).toBeInTheDocument();
  });
});

it("keeps the device match available, loaded only when opened", async () => {
  await render();
  expect(legacy).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "Device product match" }));
  expect(legacy).toHaveBeenCalledWith("one");
  expect(screen.getByRole("heading", { name: "Product match" })).toBeInTheDocument();
});
