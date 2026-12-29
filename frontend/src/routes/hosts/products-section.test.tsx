import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type {
  CurrentIdentity,
  HostIdentities,
  LifecycleFinding,
} from "../../api/hooks/use-identities";
import { createQueryWrapper, renderWithRouter } from "../../test/utils";
import type { HostWithDetails } from "./types";
import localList from "../../../../test/fixtures/localrules/list.json";
import { ProductsSection } from "./products-section";

const { identities, catalog, decide, decideHook, add, can, toast, legacy, saveDevice, deviceCatalog } =
  vi.hoisted(() => ({
    identities: vi.fn(),
    catalog: vi.fn(),
    decide: vi.fn(),
    decideHook: vi.fn(),
    add: vi.fn(),
    can: vi.fn(),
    toast: { success: vi.fn(), error: vi.fn() },
    legacy: vi.fn(),
    saveDevice: vi.fn(),
    deviceCatalog: vi.fn(),
  }));
vi.mock("../../api/hooks/use-identities", () => ({
  useHostIdentities: identities,
  useIdentityCatalog: catalog,
  useDecideIdentity: decideHook,
  useAddManualIdentity: () => ({ mutateAsync: add, isPending: false }),
}));
vi.mock("../../api/hooks/use-products", () => ({
  useProducts: deviceCatalog,
  useHostProducts: legacy,
  useSetHostProduct: () => ({ mutateAsync: saveDevice, isPending: false }),
  useClearHostProduct: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
const { auth, lookup, contribute } = vi.hoisted(() => ({
  auth: vi.fn(), lookup: vi.fn(), contribute: vi.fn(),
}));
vi.mock("../../lib/auth", () => ({ useAuth: auth }));
vi.mock("../../api/hooks/use-local-rules", () => ({
  useLocalRules: () => ({ data: localList }),
  useHostRules: lookup,
}));
vi.mock("../../api/hooks/use-rule-contribution", () => ({ useRuleContribution: contribute }));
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
const render = (host?: HostWithDetails) => {
  const { Wrapper } = createQueryWrapper();
  return renderWithRouter(<Wrapper><ProductsSection hostId="one" host={host} /></Wrapper>);
};
const row = (name: RegExp) => screen.getByRole("listitem", { name });

beforeEach(() => {
  vi.clearAllMocks();
  auth.mockReturnValue({ signedIn: false });
  lookup.mockReturnValue({ isLoading: true });
  contribute.mockReturnValue({ isPending: false });
  can.mockReturnValue(true);
  deviceCatalog.mockReturnValue({ data: { products: [{
    kind: "product", id: "devialet", name: "Devialet", manufacturer: "Devialet",
    aliases: ["Phantom"], models: ["Phantom 108 dB", "Phantom I 108 dB", "Phantom Ultimate 108 dB", "Phantom I 103 dB", "Mania"],
  }] } });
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

it("groups software by whether it runs on an endpoint", async () => {
  show({ current: [gitlab, { ...nginx, subject: { ...route, port: 0 } }] });
  await render();
  expect(screen.getByRole("list", { name: "Services" })).toHaveTextContent("GitLab");
  expect(screen.getByRole("list", { name: "Software" })).toHaveTextContent("NGINX");
  expect(screen.queryByRole("heading", { name: "Hardware" })).not.toBeInTheDocument();
});

it("shows an issuer portfolio without selecting a retail brand", async () => {
  show({});
  await render({ issuer_organization: "Sound United", related_brands: ["Denon", "Marantz"], products: [] });
  expect(screen.getByText("Certificate issuer · Sound United")).toBeVisible();
  expect(screen.getByText("Related brands · Denon, Marantz")).toBeVisible();
  expect(screen.queryByText("Confirmed device")).toBeNull();
  expect(screen.queryByText(/No product evidence/)).toBeNull();
});

describe("states", () => {
  it("shows a skeleton while loading, and no way to add", async () => {
    identities.mockReturnValue({ data: undefined, isLoading: true, isError: false });
    await render();
    const status = screen.getByRole("status", { name: "Loading products" });
    expect(status.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add product" })).not.toBeInTheDocument();
    expect(catalog).toHaveBeenCalledWith(false);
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
    expect(catalog).toHaveBeenCalledWith(true);
  });

  it("says when there is no evidence, and still takes a manual product", async () => {
    show({});
    await render();
    expect(screen.getByText(/No product evidence yet/)).toBeInTheDocument();
    expect(catalog).toHaveBeenCalledWith(false);
    expect(catalog).not.toHaveBeenCalledWith(true);
    expect(catalog).not.toHaveBeenCalledWith();
    await userEvent.click(screen.getByRole("button", { name: "Add product" }));
    expect(catalog).toHaveBeenCalledWith();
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

  it("keeps exact hits reachable above eight partial device matches", async () => {
    const base = deviceCatalog().data.products[0];
    deviceCatalog.mockReturnValue({ data: { products: Array.from({ length: 9 }, (_, i) => ({
      ...base, id: `device-${i}`, aliases: ["FRITZ!OS router"],
    })) } });
    catalog.mockReturnValue({ data: [{ id: "avm-fritz-os", name: "FRITZ!OS", kind: "os", vendor: "AVM" }] });
    await pick("FritzOS", /FRITZ!OS AVM/);
    await userEvent.click(screen.getByRole("button", { name: "Add to host" }));
    expect(add).toHaveBeenCalledWith({ product: "avm-fritz-os", version: undefined });
  });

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

it("opens rule tools for this host only when signed in", async () => {
  auth.mockReturnValue({ signedIn: true });
  can.mockReturnValue(false);
  await render();
  expect(lookup).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "Local rules" }));
  expect(lookup).toHaveBeenCalledWith("one", localList.revision);
  await userEvent.click(screen.getByRole("button", { name: "Contribute a rule" }));
  expect(screen.getByLabelText("Public product name")).toHaveValue("");
});

it("hides rule tools with authentication off", async () => {
  await render();
  expect(screen.queryByText("Local rules")).toBeNull();
  expect(screen.queryByText("Contribute a rule")).toBeNull();
});

it("keeps the device match available, loaded only when opened", async () => {
  await render();
  expect(legacy).not.toHaveBeenCalled();
  await userEvent.click(screen.getByRole("button", { name: "Device product match" }));
  expect(legacy).toHaveBeenCalledWith("one");
  expect(screen.getByRole("heading", { name: "Product match" })).toBeInTheDocument();
});

describe("device models", () => {
  const brand = { kind: "device" as const, product_id: "devialet", name: "Devialet", manufacturer: "Devialet" };
  const answer = { status: "confirmed", product_id: "devialet", reason: "From the label" };
  const button = (name: string | RegExp) => screen.getByRole("button", { name });
  const field = () => screen.getByRole("textbox", { name: "Model" });

  beforeEach(() => {
    show({});
    legacy.mockReturnValue({ data: {} });
    saveDevice.mockResolvedValue({});
  });

  it.each([
    [{ hostname: "usw-flex-2.local" }, "Ubiquiti"],
    [{ hostname: "wiim-pro-24.local" }, "WiiM"],
    [{ hostname: "WiiM-Pro-1234" }, "WiiM"],
    [{ hostname: "gwy-01.local" }, undefined],
    [{ hostname: "uswboard.local" }, undefined],
    [{ hostname: "galaxy-nas.local" }, undefined],
    [{ hostname: "phantom108db.local", vendor: "Ubiquiti" }, undefined],
    [{ hostname: "wiim-pro.local", vendor: "Ubiquiti" }, undefined],
  ])("shows a brand hint only if the catalog identifies a single brand for %j", async (host, expected) => {
    const { data } = deviceCatalog();
    deviceCatalog.mockReturnValue({ data: { products: [...data.products, {
      kind: "product", id: "ubiquiti", name: "Ubiquiti", manufacturer: "Ubiquiti",
      aliases: ["USW"], models: ["USW-Flex"],
    }, {
      kind: "product", id: "mobile", name: "Example", manufacturer: "Example",
      aliases: ["Galaxy"], models: ["Galaxy Z Flip3 5G"],
    }, {
      kind: "product", id: "wiim", name: "WiiM", manufacturer: "WiiM", aliases: [],
    }, {
      kind: "product", id: "plejd-gateway", name: "Plejd Gateway", manufacturer: "Plejd",
      aliases: ["GWY-01"],
    }, {
      kind: "product", id: "wiim-pro", name: "WiiM Pro", manufacturer: "WiiM",
      aliases: [], models: ["WiiM Pro"],
    }] } });
    await render({ ...host, products: [] });

    if (expected) {
      expect(screen.getByText("Suggested brand")).toBeVisible();
      expect(screen.getByText(expected)).toBeVisible();
    } else {
      expect(screen.queryByText("Suggested brand")).not.toBeInTheDocument();
    }
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it("offers both 108 dB models without guessing the generation or saving on selection", async () => {
    await render({ hostname: "Phantom108dB-123.local", products: [] });
    expect(screen.getByText("Suggested brand")).toBeVisible();
    expect(screen.getByText("Devialet")).toBeVisible();
    expect(screen.queryByText(/No product evidence/)).toBeNull();
    await userEvent.click(button("Choose model"));
    expect(field()).toHaveValue("");
    expect(button("Save model")).toBeDisabled();
    await userEvent.type(field(), "Phantom108dB");
    expect(button("Phantom I 108 dB")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Phantom I 103 dB" })).not.toBeInTheDocument();
    expect(screen.queryByText("Mania")).toBeNull();
    await userEvent.click(button("Phantom Ultimate 108 dB"));
    expect(field()).toHaveValue("Phantom Ultimate 108 dB");
    expect(saveDevice).not.toHaveBeenCalled();
    await userEvent.click(button("Save model"));
    expect(saveDevice).toHaveBeenCalledWith({
      hostId: "one", answer: { ...answer, model: "Phantom Ultimate 108 dB", reason: undefined },
    });
  });

  it.each([
    ["Phantom108dB-123.local", ["Phantom 108 dB", "Phantom I 108 dB", "Phantom Ultimate 108 dB"]],
    ["Phantom1080dB-123.local", ["Mania", "Phantom I 103 dB", "Phantom I 108 dB"]],
  ] as const)("uses %s only to order related catalog models", async (hostname, firstModels) => {
    const { data } = deviceCatalog();
    deviceCatalog.mockReturnValue({ data: { products: [{
      ...data.products[0],
      models: ["Mania", "Phantom I 103 dB", "Phantom I 108 dB", "Phantom Ultimate 108 dB", "Phantom 108 dB"],
    }] } });
    await render({ hostname, products: [brand] });
    await userEvent.click(button("Choose model"));

    const suggestions = within(screen.getByRole("list", { name: "Suggested models" }));
    expect(suggestions.getAllByRole("button").map(({ textContent }) => textContent).slice(0, 3)).toEqual(firstModels);
    expect(suggestions.getByRole("button", { name: "Mania" })).toBeVisible();
    expect(field()).toHaveValue("");
    expect(button("Save model")).toBeDisabled();
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it.each(["none", "unknown"])("ignores weak brand and model hints after a saved %s answer", async (status) => {
    const user = userEvent.setup();
    const { data } = deviceCatalog();
    deviceCatalog.mockReturnValue({ data: { products: [{
      ...data.products[0], models: ["Mania", "Phantom 108 dB"],
    }] } });
    legacy.mockReturnValue({ data: {
      candidates: [], platforms: [], platform_candidates: [],
      user_product: { status },
    } });
    await render({ hostname: "Phantom108dB-123.local", products: [], device_suggestions_disabled: true });
    expect(screen.queryByText("Suggested brand")).not.toBeInTheDocument();
    expect(deviceCatalog).toHaveBeenCalledWith(false);
    expect(deviceCatalog).not.toHaveBeenCalledWith(true);

    await user.click(button("Device product match"));
    await user.click(button("Change"));
    await user.type(screen.getByRole("searchbox", { name: "Search the product catalog" }), "devialet");
    await user.click(button("Choose model"));
    const suggestions = within(screen.getByRole("list", { name: "Suggested models" }));
    expect(suggestions.getAllByRole("button").map(({ textContent }) => textContent)).toEqual(["Mania", "Phantom 108 dB"]);
    expect(field()).toHaveValue("");
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it("prioritizes the same weak model hints in the device product match picker", async () => {
    const user = userEvent.setup();
    const { data } = deviceCatalog();
    deviceCatalog.mockReturnValue({ data: { products: [{
      ...data.products[0], models: ["Mania", "Phantom 108 dB"],
    }] } });
    legacy.mockReturnValue({ data: {
      candidates: [], platforms: [], platform_candidates: [],
      user_product: { ...answer, product_name: "Devialet" },
    } });
    await render({ hostname: "Phantom108dB-123.local", products: [brand] });
    await user.click(button("Device product match"));
    const savedAnswer = screen.getByRole("group", { name: "Your answer" });
    await user.click(within(savedAnswer).getByRole("button", { name: "Choose model" }));

    const suggestions = within(screen.getByRole("list", { name: "Suggested models" }));
    expect(suggestions.getAllByRole("button").map(({ textContent }) => textContent)).toEqual(["Phantom 108 dB", "Mania"]);
    expect(field()).toHaveValue("");
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it("shows the detected model and opens a prefilled override without saving", async () => {
    const model = "Phantom 108 dB";
    const user = userEvent.setup();
    await render({ products: [{ ...brand, model, detection_source: "mdns" }] });
    expect(screen.getByText("Devialet Phantom 108 dB")).toBeVisible();
    expect(screen.getByText("Detected from mDNS")).toBeVisible();
    expect(screen.queryByText("Confirmed device")).not.toBeInTheDocument();
    expect(legacy).not.toHaveBeenCalled();
    expect(catalog).toHaveBeenCalledWith(false);

    await user.click(button("Override model"));
    expect(field()).toHaveValue(model);
    expect(field()).toHaveAccessibleDescription("Phantom 108 dB · Detected from mDNS");
    expect(screen.getByRole("list", { name: "Suggested models" })).toHaveTextContent("Phantom I 108 dB");
    expect(button("Phantom 108 dB")).toBeVisible();
    expect(button("Phantom Ultimate 108 dB")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Mania" })).not.toBeInTheDocument();
    await user.click(button("Phantom I 108 dB"));
    expect(field()).toHaveValue("Phantom I 108 dB");
    await user.click(button("Cancel"));
    expect(screen.getByText("Devialet Phantom 108 dB")).toBeVisible();
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it("prefills a Ubiquiti model reported by a TLS certificate and searches other models", async () => {
    const user = userEvent.setup();
    const product = {
      kind: "device" as const, product_id: "ubiquiti", name: "Ubiquiti", manufacturer: "Ubiquiti",
      model: "USW-Flex", detection_source: "cert" as const,
    };
    deviceCatalog.mockReturnValue({ data: { products: [{
      kind: "product", id: product.product_id, name: product.name, manufacturer: product.manufacturer,
      aliases: [], models: ["USW-Flex", "USW-Flex-Mini", "USW-Lite-8-PoE", "UDM-Pro"],
    }] } });
    await render({ products: [product] });
    expect(screen.getByText("Ubiquiti USW-Flex")).toBeVisible();
    expect(screen.getByText("Detected from TLS certificate")).toBeVisible();
    expect(legacy).not.toHaveBeenCalled();

    await user.click(button("Override model"));
    expect(field()).toHaveValue("USW-Flex");
    expect(button("USW-Flex-Mini")).toBeVisible();
    expect(screen.queryByRole("button", { name: "UDM-Pro" })).not.toBeInTheDocument();
    await user.clear(field());
    await user.type(field(), "usw mini");
    expect(button("USW-Flex-Mini")).toBeVisible();
    expect(screen.queryByRole("button", { name: "USW-Flex" })).not.toBeInTheDocument();
    await user.click(button("USW-Flex-Mini"));
    expect(saveDevice).not.toHaveBeenCalled();
    await user.click(button("Save model"));
    expect(saveDevice).toHaveBeenCalledWith({
      hostId: "one", answer: { status: "confirmed", product_id: product.product_id, model: "USW-Flex-Mini" },
    });
  });

  it("preserves a brand confirmation's note when overriding a PTR model", async () => {
    const model = "Phantom 108 dB";
    const user = userEvent.setup();
    legacy.mockReturnValue({ data: {
      candidates: [], platforms: [], platform_candidates: [],
      user_product: { ...answer, product_name: "Devialet" },
    } });
    await render({ products: [{ ...brand, model, detection_source: "ptr" }] });
    expect(screen.getByText("Detected from PTR")).toBeVisible();

    await user.click(button("Device product match"));
    const savedAnswer = screen.getByRole("group", { name: "Your answer" });
    expect(savedAnswer).toHaveTextContent(answer.reason);
    expect(savedAnswer).not.toHaveTextContent(model);
    expect(screen.getByText("No definitive catalog match")).toBeVisible();
    await user.click(within(savedAnswer).getByRole("button", { name: "Choose model" }));
    expect(field()).toHaveValue(model);
    await user.clear(field());
    expect(button("Save model")).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Clear model" })).not.toBeInTheDocument();
    await user.click(button("Phantom Ultimate 108 dB"));
    expect(saveDevice).not.toHaveBeenCalled();
    await user.click(button("Save model"));
    expect(saveDevice).toHaveBeenCalledOnce();
    expect(saveDevice).toHaveBeenCalledWith({
      hostId: "one", answer: { ...answer, model: "Phantom Ultimate 108 dB" },
    });
  });

  it("shows a detected HP brand with an empty custom model field", async () => {
    const user = userEvent.setup();
    await render({ products: [{
      kind: "device", product_id: "hp-printers", name: "HP", manufacturer: "HP", detection_source: "ptr",
    }] });
    expect(screen.getByText("HP")).toBeVisible();
    expect(screen.getByText("Detected from PTR")).toBeVisible();
    expect(screen.queryByText("Confirmed device")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Override model" })).not.toBeInTheDocument();

    await user.click(button("Choose model"));
    expect(screen.getByText("Detected from PTR")).toBeVisible();
    expect(field()).toHaveValue("");
    expect(button("Save model")).toBeDisabled();
    expect(screen.queryByRole("list", { name: "Suggested models" })).not.toBeInTheDocument();
    await user.type(field(), "LaserJet M404dn");
    expect(saveDevice).not.toHaveBeenCalled();
    await user.click(button("Save model"));
    expect(saveDevice).toHaveBeenCalledWith({
      hostId: "one", answer: { status: "confirmed", product_id: "hp-printers", model: "LaserJet M404dn" },
    });
  });

  it("accepts a custom model on a confirmed brand and preserves the note on retry", async () => {
    legacy.mockReturnValue({ data: { user_product: answer } });
    saveDevice.mockRejectedValueOnce(new Error("Server unavailable"));
    await render({ products: [brand] });
    expect(screen.getByText("Devialet")).toBeVisible();
    await userEvent.click(button("Choose model"));
    fireEvent.change(field(), { target: { value: "x".repeat(121) } });
    expect(screen.getByRole("alert")).toHaveTextContent("121 of 120");
    expect(button("Save model")).toBeDisabled();
    fireEvent.change(field(), { target: { value: "  My model " } });
    await userEvent.click(button("Save model"));
    expect(toast.error).toHaveBeenCalledWith("Server unavailable");
    expect(field()).toHaveValue("  My model ");
    await userEvent.click(button("Save model"));
    expect(saveDevice).toHaveBeenLastCalledWith({ hostId: "one", answer: { ...answer, model: "My model" } });
    expect(screen.queryByRole("form")).toBeNull();
  });

  it("displays the model and clears only the model", async () => {
    const model = "Phantom I 108 dB";
    legacy.mockReturnValue({ data: { user_product: { ...answer, model } } });
    await render({ products: [{ ...brand, model }] });
    expect(screen.getByText("Devialet Phantom I 108 dB")).toBeVisible();
    expect(screen.getByText("Confirmed device")).toBeVisible();
    await userEvent.click(button("Edit model"));
    expect(field()).toHaveValue(model);
    await userEvent.clear(field());
    await userEvent.click(button("Clear model"));
    expect(saveDevice).toHaveBeenCalledWith({ hostId: "one", answer: { ...answer, model: undefined } });
  });

  it("accepts an unlisted model for a hardware family without catalog variants", async () => {
    const id = "vacuum";
    const name = "Lab Vacuum";
    catalog.mockReturnValue({ data: [{ id, name, vendor: "Lab", kind: "hardware" }] });
    deviceCatalog.mockReturnValue({ data: { products: [
      { id, name, manufacturer: "Lab", aliases: [], kind: "product" },
      { id: "software", name: "Lab App", manufacturer: "Lab", aliases: [], kind: "product" },
    ] } });
    await render();
    const user = userEvent.setup();
    await user.click(button("Add product"));
    await user.type(screen.getByRole("searchbox"), "Lab");
    expect(screen.queryByRole("button", { name: /Lab App · Choose model/ })).toBeNull();
    await user.click(button(/Lab Vacuum · Choose model/));
    await user.type(field(), "Series 7");
    await user.click(button("Save model"));
    expect(saveDevice).toHaveBeenCalledWith({
      hostId: "one", answer: { status: "confirmed", product_id: id, model: "Series 7" },
    });
    expect(add).not.toHaveBeenCalled();
  });

  it.each(["devialet", "phantom108db", "mania"])("finds the picker via Add product for %s", async (query) => {
    await render();
    await userEvent.click(button("Add product"));
    await userEvent.type(screen.getByRole("searchbox"), query);
    await userEvent.click(button(/Devialet · Choose model/));
    expect(button("Phantom I 108 dB")).toBeVisible();
    await userEvent.click(button("Cancel"));
    expect(add).not.toHaveBeenCalled();
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it("preserves a removed private product and explains how to replace it", async () => {
    const product_id = "retired-speaker";
    const model = "Custom 1";
    legacy.mockReturnValue({ data: { user_product: { ...answer, product_name: "", product_id, model } } });
    await render({ products: [{ kind: "device", product_id, name: product_id, model }] });
    await userEvent.click(button("Edit model"));
    expect(screen.getByText(/no longer in the catalog/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Save model" })).toBeNull();
    await userEvent.click(button("Cancel"));
    expect(screen.getByText("retired-speaker Custom 1")).toBeVisible();
    expect(saveDevice).not.toHaveBeenCalled();
  });

  it("keeps custom entry available when model suggestions fail", async () => {
    const refetch = vi.fn();
    deviceCatalog.mockReturnValue({ isError: true, refetch });
    await render({ products: [brand] });
    await userEvent.click(button("Choose model"));
    expect(screen.getByRole("status")).toHaveTextContent("Could not load model suggestions");
    await userEvent.click(button("retry"));
    expect(refetch).toHaveBeenCalledOnce();
    await userEvent.type(field(), "Custom");
    await userEvent.click(button("Save model"));
    expect(saveDevice).toHaveBeenCalledWith({
      hostId: "one", answer: { status: "confirmed", product_id: "devialet", model: "Custom" },
    });
  });

  it("indicates when suggestions are loading", async () => {
    deviceCatalog.mockReturnValue({ isLoading: true });
    await render({ products: [brand] });
    await userEvent.click(button("Choose model"));
    expect(screen.getByRole("status")).toHaveTextContent("Loading model suggestions");
    expect(field()).toBeEnabled();
  });

  it("blocks edits if the existing answer cannot be loaded", async () => {
    legacy.mockReturnValue({ isError: true });
    await render({ vendor: "Devialet", products: [] });
    await userEvent.click(button("Choose model"));
    expect(screen.getByText("Could not load the saved product.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Save model" })).toBeNull();
  });

  it("shows saved models to read-only users without edit controls", async () => {
    can.mockReturnValue(false);
    await render({ products: [{ ...brand, model: "Mania" }] });
    expect(screen.getByText("Devialet Mania")).toBeVisible();
    expect(screen.queryByRole("button", { name: /model/i })).toBeNull();
  });
});
