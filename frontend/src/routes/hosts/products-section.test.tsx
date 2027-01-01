import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import catalog from "../../../../test/fixtures/identity/catalog.json";
import fixtures from "../../../../test/fixtures/identity/requests.json";
import { useHost } from "../../api/hooks/use-hosts";
import { useSessionCache } from "../../api/query-client";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { identityCase } from "../../test/identity";
import { createQueryWrapper, deferred } from "../../test/utils";
import { ProductsSection } from "./products-section";
import { api } from "../../test/api";

vi.mock("../../api/client", () => import("../../test/api"));
const { GET: get, POST: post, PUT: put } = api;

const request = (name: string) => fixtures.requests.find((item) => item.name === name)!;
const ok = (data: unknown) => ({ data, response: new Response() });
const products = catalog.products.map((p) => ({ ...p, source: p.origin, firmware: p.id === "synology-dsm" }));
let identity = identityCase("hint-only");
let history: unknown;
const user = userEvent.setup();
const click = (name: string) => user.click(screen.getByRole("button", { name }));
const posted = () => post.mock.lastCall?.[1].body;

function Detail() {
  useSessionCache();
  const { data } = useHost("device");
  return data && <ProductsSection hostId="device" host={data} />;
}

const technical = "Technical details and decision history";
const device = /^Device /;
const os = /^OS /;
const softwareRow = /^Software /;

async function open(...rows: (string | RegExp)[]) {
  const { Wrapper, queryClient } = createQueryWrapper();
  render(<Detail />, { wrapper: Wrapper });
  await screen.findByRole("region", { name: "Products" });
  for (const name of rows) await user.click(screen.getByRole("button", { name }));
  return queryClient;
}

beforeEach(() => {
  vi.resetAllMocks();
  resetAuthForTests();
  markSignedIn({ role: "admin" });
  identity = identityCase("hint-only");
  history = request("decision-history").response.body;
  get.mockImplementation(async (path) => {
    if (path === "/hosts/device") return ok({ id: "device", ip_address: "192.0.2.10", identity });
    if (path === "/catalog/products") return ok({ products });
    if (path === "/hosts/device/identity/decisions") return ok(history);
    throw Error(path);
  });
  post.mockResolvedValue(ok({}));
  put.mockResolvedValue(ok({}));
});

it("shows Talos Linux once and explains the certificate without repeating a generic Linux guess", async () => {
  const osAnswer = {
    ...identity.os, state: "accepted", source: "observed", label: "Talos Linux", product_id: "talos-linux",
    shown: { label: "Talos Linux", state: "accepted", source: "certificate", target: { product_id: "talos-linux", label: "Talos Linux" } },
    family: "Linux", evidence: { source: "certificate", state: "fresh", observed_at: "2026-01-01T00:00:00Z" },
  };
  get.mockResolvedValueOnce(ok({
    id: "device", ip_address: "192.0.2.10", identity: { ...identity, os: osAnswer },
    os_detected: { name: "Linux", family: "Linux" },
  }));
  await open(os);
  expect(screen.getByRole("button", { name: "OS Talos Linux" })).toBeVisible();
  expect(screen.getByText(/TLS certificate on TCP port 50000 names both talos and talos.default/)).toBeVisible();
  await click(technical);
  expect(screen.queryByText(/Nmap guess · Linux/)).toBeNull();
  expect(screen.queryByText("Conflicting evidence")).toBeNull();
});

it.each([
  ["catalog", "tvOS", /catalog lists this operating system/],
  ["snmp", "tvOS 18.4", /SNMP description/],
  ["mdns.service", "tvOS 18.2", /system version over mDNS/],
  ["mdns.device", "macOS 15", /system version over mDNS/],
  ["ubiquiti.discovery", "UniFi AP firmware 6.5.12", /through UniFi discovery/],
  ["hp.printer", "LaserJet Pro 4300 firmware 1.2.3", /through IPP/],
] as const)("explains the OS from %s", async (source, label, explanation) => {
  const base = identityCase("known-os-without-family");
  const answer = {
    ...base.os, source: source === "catalog" ? "catalog" : "observed",
    shown: { ...base.os.shown, source, label },
  };
  get.mockResolvedValueOnce(ok({ id: "device", identity: { ...base, os: answer }, os_applicability: "embedded" }));
  await open(os);
  expect(screen.getByRole("button", { name: `OS ${label}` })).toBeVisible();
  expect(screen.getByText(explanation)).toBeVisible();
});

it("explains a joined device's OS separately from the selected address", async () => {
  const base = identityCase("known-os-without-family");
  const answer = { ...base.os, source: "catalog", shown: { ...base.os.shown, source: "catalog", label: "DSM" } };
  get.mockResolvedValueOnce(ok({
    id: "device", ip_address: "192.0.2.12", address_identity: identity, identity: { ...base, os: answer },
  }));
  await open(os);
  expect(screen.getByText(/catalog lists this operating system/)).toBeVisible();
  expect(screen.getByText("For 192.0.2.12")).toBeVisible();
  expect(screen.getByText("We don’t know yet.")).toBeVisible();
});

it("shows the Roon discovery source and rejects that software at its endpoint", async () => {
  const base = identityCase("observation-contradicts-a-stated-version").software[0];
  const product = { product_id: "roon-server", label: "Roon Server" };
  const scope = { type: "endpoint", address: "192.0.2.10", transport: "udp", port: 9003 } as const;
  identity = { ...identity, software: [{
    ...base, ...product, scope, source: "observed", decision_ids: [], version: "2.0", build: "1234",
    shown: { label: "Roon Server", state: "accepted", source: "roon.discovery", target: product },
  }] };
  await open(softwareRow);
  expect(screen.getByText("Roon Server · 2.0 · build 1234 · 192.0.2.10 · 9003/udp")).toBeVisible();
  expect(screen.getByText(/The server answered through Roon discovery/)).toBeVisible();
  await click("Wrong");
  expect(posted()).toEqual({ action: "reject", kind: "software", product_id: "roon-server", scope, supersedes: [] });
});

it("keeps the raw nmap match separate from the OS answer", async () => {
  get.mockResolvedValueOnce(ok({
    id: "device", ip_address: "192.0.2.10", identity,
    os_detected: { name: "Example storage device", confidence: 100, open_and_closed_tcp: false },
  }));
  await open(technical);
  expect(screen.getByRole("region", { name: "Products" })).toHaveTextContent(/Operating system.*Unidentified/);
  expect(screen.getByText(/Nmap guess · Example storage device/)).toHaveTextContent(
    "100% match · Missing an open or closed TCP port",
  );
  expect(screen.queryByText(/Accepted|Confirm OS/)).toBeNull();
});

it("never presents a suggestion as accepted and accepts it without looking up another product", async () => {
  await open(device);
  expect(screen.getByText(/Our best guess/)).toBeVisible();
  expect(screen.queryByText(/Accepted|Supported/)).toBeNull();
  expect(get).toHaveBeenCalledTimes(1);
  await click("Correct");
  expect(posted()).toEqual(request("select-suggested-product").body);
  await waitFor(() => expect(screen.getByRole("heading", { name: "Products" })).toHaveFocus());
});

it.each([{ is_vip: true }, { hardware: "virtual" }, { ip_vacated: true }])(
  "keeps hardware unidentified when only the adapter vendor is known on %o",
  async (fields) => {
    get.mockResolvedValueOnce(ok({
      id: "device", ip_address: "192.0.2.10", vendor: "Devialet", ...fields,
      identity: identityCase("vendor-hint-is-not-hardware"),
    }));
    await open();
    const panel = screen.getByRole("region", { name: "Products" });
    expect(within(panel).getByRole("button", { name: "Device —" })).toBeVisible();
    expect(panel).toHaveTextContent(/MAC.*Devialet/);
    expect(panel).not.toHaveTextContent(/Suggested brand|Choose model/);
    expect(get).toHaveBeenCalledTimes(1);
  },
);

it.each(["Catalog product", "Product family"])("selects the same model through %s", async (entry) => {
  await open(device);
  await click("Choose another");
  const search = screen.getByRole("searchbox");
  expect(search).toHaveFocus();
  if (entry === "Product family") await user.selectOptions(await screen.findByLabelText(entry), "apple-iphone");
  else await user.type(search, "iphone 15");
  await user.selectOptions(await screen.findByLabelText("Catalog product"), "apple-iphone-15");
  await click("Save hardware");
  expect(posted()).toEqual(request("select-suggested-product").body);
});

it("shows conflicting choices and replaces every live answer", async () => {
  identity = identityCase("merge-disputes-choices-forward");
  await open(device, technical);
  expect(screen.getByText("Conflict")).toBeVisible();
  expect(screen.getAllByText(/Choice · iPhone/)).toHaveLength(2);
  expect(screen.queryByRole("button", { name: "None" })).toBeNull();
  await click("Unknown");
  expect(posted()).toEqual({ action: "unknown", kind: "hardware", scope: { type: "host" }, supersedes: ["d1", "d2"] });
});

it("keeps stale evidence and support review visible", async () => {
  identity = identityCase("private-match-renews-nothing");
  await open(device, technical);
  expect(screen.getByText(/Stale evidence/)).toBeVisible();
  expect(screen.getByText("Support needs review")).toBeVisible();
  await click("Unknown");
  expect(posted()).toMatchObject({ action: "unknown", supersedes: ["d1"] });
});

it("rejects only the suggestion, leaving a different accepted choice alone", async () => {
  identity = identityCase("operator-choice-over-fresh-hint");
  await open(technical);
  await click("Reject iPhone 15 · hardware · Host");
  expect(posted()).toEqual(request("reject-hint").body);
});

it("undoes a rejected answer", async () => {
  identity = identityCase("rejection-hides-one-target");
  await open(technical);
  expect(screen.getByText(/Rejected · iPhone 15/)).toBeVisible();
  await click("Undo rejection of iPhone 15 · hardware · Host");
  expect(posted()).toEqual({ action: "revoke", supersedes: ["d1"] });
});

it("omits the empty OS row and keeps the fingerprint in technical details", async () => {
  get.mockResolvedValueOnce(ok({ id: "device", identity, os_applicability: "embedded", os_detected: { name: "Lovebox" } }));
  await open();
  expect(screen.queryByRole("button", { name: os })).toBeNull();
  expect(screen.queryByText(/Lovebox/)).toBeNull();
  await click(technical);
  expect(screen.getByText(/Nmap guess · Lovebox/)).toBeVisible();
  await click("Set OS");
  expect(screen.getByLabelText("Catalog product")).toBeVisible();
});

it("saves DSM without a kernel family", async () => {
  identity = identityCase("known-os-without-family");
  await open(os);
  await click("Choose another");
  await user.type(screen.getByLabelText(/Version/), "7.2");
  await click("Save OS");
  expect(posted()).toEqual({
    action: "select", kind: "os", product_id: "synology-dsm", version: "7.2", scope: { type: "host" }, supersedes: [],
  });
  expect(put).not.toHaveBeenCalled();
});

it.each([["banner-grab", "Service banner"], ["nmap-script", "Nmap script banner"]])(
  "identifies software evidence from %s", async (source, label) => {
    const answer = identityCase("observation-contradicts-a-stated-version").software[0];
    identity = { ...identity, software: [{
      ...answer, source: "observed", evidence: { ...answer.evidence!, source },
    }] };
    await open(technical);
    expect(screen.getByText(new RegExp(label))).toBeVisible();
  },
);

it("corrects a stated release at exactly the supplied endpoint", async () => {
  identity = identityCase("observation-contradicts-a-stated-version");
  await open(softwareRow);
  await click("Choose another");
  const version = screen.getByLabelText(/Version/);
  expect(version).toHaveValue("1.40");
  await user.clear(version);
  await user.type(version, "1.41");
  await click("Save software");
  expect(posted()).toEqual(request("correct-software-version").body);
});

it("does not supersede the same product on another virtual host", async () => {
  identity = identityCase("different-virtual-hosts-are-independent");
  await open(softwareRow);
  await click("Add software");
  await user.type(screen.getByLabelText("Port"), "443");
  await user.type(screen.getByLabelText(/Virtual host/), "other.example.test");
  await user.selectOptions(await screen.findByLabelText("Catalog product"), "nginx");
  await click("Save software");
  expect(posted()).toMatchObject({
    kind: "software", scope: { address: "192.0.2.10", port: 443, transport: "tcp", virtual_host: "other.example.test" },
    supersedes: [],
  });
});

it("keeps an unlisted draft after 409 and waits for a deliberate new decision", async () => {
  identity = identityCase("operator-choice-over-fresh-hint");
  post.mockImplementationOnce(async () => {
    identity = identityCase("private-match-renews-nothing");
    identity = { ...identity, hardware: { ...identity.hardware, decision_ids: ["d2"] } };
    return { response: new Response(null, { status: 409 }), error: request("losing-concurrent-write").response.body };
  });
  await open(device);
  await click("Choose another");
  await user.click(screen.getByLabelText("Enter an unlisted name"));
  await user.type(screen.getByLabelText("Unlisted name"), "Workshop sensor");
  await user.type(screen.getByLabelText(/Reason/), "Sticker");
  await click("Save hardware");
  expect(await screen.findByRole("alert")).toHaveTextContent(/hardware changed/);
  expect(await screen.findByText("iPhone 13")).toBeVisible();
  expect(screen.getByLabelText("Unlisted name")).toHaveValue("Workshop sensor");
  expect(screen.getByLabelText(/Reason/)).toHaveValue("Sticker");
  expect(posted().supersedes).toEqual(["d1"]);
  expect(post).toHaveBeenCalledTimes(1);
  await click("Save hardware");
  expect(posted()).toMatchObject({ label: "Workshop sensor", reason: "Sticker", supersedes: ["d2"] });
});

it.each(["operator", "readonly"] as const)("lets %s read history without editing", async (role) => {
  markSignedIn({ role });
  await open(technical);
  await click("Decision history");
  expect(await screen.findByText("Label on the box")).toBeVisible();
  expect(screen.queryByRole("button", { name: /Undo|Correct|Choose another|Wrong/ })).toBeNull();
});

it("shows a private choice without reasons or local products when authentication is off", async () => {
  resetAuthForTests();
  markSessionKnown();
  history = { data: [{ id: "hidden", kind: null, action: "select", scope: null, label: null, reason: "",
    state: "live", decided_at: "2026-02-01T00:00:00Z" }] };
  await open(device, technical);
  await click("Decision history");
  expect(await screen.findByText("Private choice")).toBeVisible();
  await user.click(screen.getByRole("button", { name: /^Undo Private choice/ }));
  expect(posted()).toEqual({ action: "revoke", supersedes: ["hidden"] });
  await click("Choose another");
  expect(await screen.findByLabelText("Catalog product")).toBeVisible();
  expect(screen.queryByText(/Lab Sensor/)).toBeNull();
  expect(screen.queryByLabelText(/Reason/)).toBeNull();
});

it("keeps local product search in memory and restores focus on Escape", async () => {
  const client = await open(device);
  const button = screen.getByRole("button", { name: "Choose another" });
  await user.click(button);
  await user.type(screen.getByRole("searchbox"), "Lab Sensor");
  expect(within(await screen.findByLabelText("Catalog product")).getByText(/Lab Sensor/)).toBeVisible();
  expect([location.href, window.history.state, { ...localStorage }, { ...sessionStorage }, get.mock.calls].map((x) =>
    JSON.stringify(x)).join(" ")).not.toMatch(/Lab Sensor|local-lab-sensor/);
  await user.keyboard("{Escape}");
  await waitFor(() => expect(button).toHaveFocus());
  act(() => markSignedIn({ role: "readonly" }));
  expect(client.getQueryData(["catalog"])).toBeUndefined();
});

it.each([
  ["unknown-hides-suggestions", 0, "Unknown"],
  ["conflicting-hardware-signals", 0, "Conflicting evidence"],
] as const)("distinguishes %s[%i] from a suggestion", async (name, index, label) => {
  markSignedIn({ role: "readonly" });
  identity = identityCase(name, index);
  await open(technical);
  expect(screen.getByText(label)).toBeVisible();
  expect(screen.queryByText(/Suggestion/)).toBeNull();
});

it("shows the maker and type and lets the operator select a conflicting device report", async () => {
  const first = identity.hardware.suggestions[0]!;
  identity = { ...identity, hardware: {
    ...identity.hardware, state: "unidentified", label: null, description: "Example Audio · TV / media", suggestion_state: "conflicting",
    suggestions: [
      { ...first, product_id: "wiim-pro-plus", label: "WiiM Pro Plus", source: "observed" },
      { ...first, product_id: null, label: "WiiM Pro Receiver", source: "observed" },
    ],
  } };
  await open(technical);
  expect(screen.getByText("Example Audio · TV / media")).toBeVisible();
  expect(screen.getByText("Conflicting evidence")).toBeVisible();
  expect(screen.getByRole("button", { name: "Accept WiiM Pro Plus · hardware · Host" })).toBeVisible();
  await click("Accept WiiM Pro Receiver · hardware · Host");
  expect(posted()).toMatchObject({ action: "select", kind: "hardware", label: "WiiM Pro Receiver" });
});

it("sends the resolved detection for confirmation and resets through the OS endpoint", async () => {
  identity = identityCase("os-reset-restores-latest-detection");
  await open(os);
  put.mockImplementationOnce(async () => {
    identity = { ...identity, os: { ...identity.os, source: "operator", decision_ids: ["pin"] } };
    return ok({});
  });
  await click("Correct");
  expect(put).toHaveBeenCalledWith("/hosts/device/os", {
    body: { confirm: true, family: "Linux", name: "Debian", version: "12" },
  });
  await user.click(await screen.findByRole("button", { name: "Automatic" }));
  expect(put.mock.lastCall?.[1].body).toEqual({ automatic: true });
});

it("opens empty history on demand, then displays an error when a reload fails", async () => {
  history = { data: [] };
  await open(technical);
  await click("Decision history");
  expect(await screen.findByText("No decisions yet.")).toBeVisible();
  await click("Decision history");
  get.mockResolvedValueOnce({ error: {}, response: new Response(null, { status: 503 }) });
  await click("Decision history");
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not load decision history");
});

it("allows undo for an inactive endpoint but never for an ended decision or an undo", async () => {
  await open(technical);
  await click("Decision history");
  const region = within(screen.getByRole("region", { name: "Decision history" }));
  await region.findByText(/inactive/);
  const buttons = region.getAllByRole("button", { name: /^Undo / });
  expect(buttons).toHaveLength(2);
  expect(buttons[0]).toHaveAccessibleName(/Plex Media Server.*32400\/tcp/);
  await user.click(buttons[0]);
  expect(posted()).toEqual({ action: "revoke", supersedes: ["d5"] });
});

it("keeps an editor open on a failed save and lets the user cancel", async () => {
  await open(device);
  post.mockResolvedValueOnce({ error: { message: "Catalog unavailable" }, response: new Response(null, { status: 503 }) });
  await click("Choose another");
  await user.selectOptions(await screen.findByLabelText("Product family"), "apple-iphone");
  await click("Save hardware");
  expect(await screen.findByRole("alert")).toHaveTextContent("Catalog unavailable");
  expect(screen.getByLabelText("Catalog product")).toHaveValue("apple-iphone");
  await click("Cancel");
  expect(screen.queryByRole("form")).toBeNull();
});

it("locks a decision through both the write and the host refresh", async () => {
  await open(device);
  await click("Choose another");
  await user.selectOptions(await screen.findByLabelText("Catalog product"), "apple-iphone-6");
  const form = screen.getByRole("form");
  const write = deferred<ReturnType<typeof ok>>();
  const refresh = deferred<ReturnType<typeof ok>>();
  post.mockReturnValue(write.promise);
  get.mockReturnValueOnce(refresh.promise);
  act(() => {
    fireEvent.submit(form);
    fireEvent.submit(form);
  });
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  await act(async () => write.resolve(ok({})));
  await waitFor(() => expect(get).toHaveBeenCalledTimes(3));
  fireEvent.submit(form);
  await act(async () => refresh.resolve(ok({ identity })));
  await waitFor(() => expect(form).not.toBeInTheDocument());
  expect(post).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("alert")).toBeNull();
});

it("locks OS confirmation before the pending state renders", async () => {
  identity = identityCase("os-reset-restores-latest-detection");
  await open(os);
  const write = deferred<ReturnType<typeof ok>>();
  put.mockReturnValue(write.promise);
  const button = screen.getByRole("button", { name: "Correct" });
  act(() => { button.click(); button.click(); });
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
  await act(async () => write.resolve(ok({})));
  await waitFor(() => expect(button).toBeEnabled());
  expect(put).toHaveBeenCalledTimes(1);
});

async function typeName(name: string) {
  await user.click(screen.getByLabelText("Enter an unlisted name"));
  await user.type(screen.getByLabelText("Unlisted name"), name);
}

it("recognizes a typed model and supersedes the prior hardware label", async () => {
  identity = identityCase("operator-choice-over-fresh-hint");
  identity = { ...identity, hardware: { ...identity.hardware, product_id: null, support: "not-assessed" } };
  await open(device, technical);
  expect(screen.getByText(/Not in catalog/)).toBeVisible();
  await click("Choose another");
  const name = screen.getByLabelText("Unlisted name");
  await user.clear(name);
  await user.type(name, "  IPHONE 6 ");
  expect(screen.getByRole("status")).toHaveTextContent("Recognized catalog product · iPhone 6");
  await click("Save hardware");
  expect(posted()).toEqual({ action: "select", kind: "hardware", scope: { type: "host" },
    product_id: "apple-iphone-6", supersedes: ["d1"] });
});

it("reselects a rejected catalog model with the rejection ID", async () => {
  identity = identityCase("rejection-hides-one-target");
  await open(device);
  await click("Choose another");
  await user.selectOptions(await screen.findByLabelText("Catalog product"), "apple-iphone-15");
  await click("Save hardware");
  expect(posted()).toMatchObject({ product_id: "apple-iphone-15", supersedes: ["d1"] });
});

it("uses the OS product ID and its rejection when DSM is typed", async () => {
  identity = { ...identity, os: { ...identity.os, rejected: [
    { decision_id: "rejected", label: "DSM", product_id: "synology-dsm" },
  ] } };
  await open(os);
  await click("Choose another");
  await user.selectOptions(screen.getByLabelText("OS family"), "Linux");
  await typeName("dSm");
  await click("Save OS");
  expect(posted()).toEqual({ action: "select", kind: "os", family: "Linux", scope: { type: "host" },
    product_id: "synology-dsm", supersedes: ["rejected"] });
});

it.each([["32400", ["d1"]], ["32401", []]] as const)(
  "matches a software alias only at port %s", async (port, supersedes) => {
    identity = identityCase("observation-contradicts-a-stated-version");
    await open(softwareRow);
    get.mockResolvedValueOnce(ok({ products: products.map((p) =>
      p.id === "plex" ? { ...p, aliases: ["Plex Server"] } : p) }));
    await click("Add software");
    await user.type(screen.getByLabelText("Port"), port);
    await typeName(" plex SERVER ");
    await click("Save software");
    expect(posted()).toMatchObject({ product_id: "plex", supersedes, scope: { port: Number(port) } });
    expect(posted()).not.toHaveProperty("label");
  },
);

it("requires a choice for an ambiguous alias and keeps partial matches unlisted", async () => {
  await open(device);
  get.mockResolvedValueOnce(ok({ products: products.map((p) =>
    p.id === "apple-iphone-6" || p.id === "apple-iphone-15" ? { ...p, aliases: ["Phone"] } : p) }));
  await click("Choose another");
  await typeName("Phon");
  expect(screen.queryByRole("status")).toBeNull();
  await user.type(screen.getByLabelText("Unlisted name"), "e");
  expect(screen.getByRole("alert")).toHaveTextContent(/Several products/);
  expect(screen.getByRole("button", { name: "Save hardware" })).toBeDisabled();
  await user.selectOptions(screen.getByLabelText("Catalog product"), "apple-iphone-15");
  await click("Save hardware");
  expect(posted()).toEqual(request("select-suggested-product").body);
});

it("requires explicit undo before replacing an unlisted software choice at this endpoint", async () => {
  const software = identityCase("observation-contradicts-a-stated-version").software[0];
  identity = { ...identity, software: [{ ...software, product_id: null, support: "not-assessed" }] };
  history = { data: [{ id: "d1", kind: "software", scope: software.scope, action: "select",
    label: software.label, product_id: null, state: "live", decided_at: "2026-02-01T00:00:00Z" }] };
  await open(softwareRow, technical);
  await click("Decision history");
  const region = within(screen.getByRole("region", { name: "Decision history" }));
  expect(await region.findByText(/Plex Media Server · Not in catalog/)).toBeVisible();
  await click("Add software");
  await user.type(screen.getByLabelText("Port"), "32400");
  await user.selectOptions(screen.getByLabelText("Catalog product"), "plex");
  const save = screen.getByRole("button", { name: "Save software" });
  expect(save).toBeDisabled();
  expect(post).not.toHaveBeenCalled();
  post.mockImplementationOnce(async () => {
    identity = { ...identity, software: [] };
    return ok({});
  });
  await click("Undo Plex Media Server · 192.0.2.10 · 32400/tcp");
  await waitFor(() => expect(save).toBeEnabled());
  expect(post).toHaveBeenCalledTimes(1);
  expect(posted()).toEqual({ action: "revoke", supersedes: ["d1"] });
  await user.click(save);
  expect(posted()).toMatchObject({ product_id: "plex", supersedes: [] });
});

it("keeps release fields while searching and clears them when the product changes", async () => {
  identity = identityCase("observation-contradicts-a-stated-version");
  await open(softwareRow);
  await click("Choose another");
  const version = screen.getByLabelText(/Version/);
  const edition = screen.getByLabelText("Edition");
  const build = screen.getByLabelText("Build");
  await user.type(edition, "Plus");
  await user.type(build, "3");
  const search = screen.getByRole("searchbox");
  await user.type(search, "nginx");
  await user.clear(search);
  await user.selectOptions(screen.getByLabelText("Catalog product"), "plex");
  expect(version).toHaveValue("1.40");
  expect(edition).toHaveValue("Plus");
  expect(build).toHaveValue("3");
  await user.selectOptions(screen.getByLabelText("Catalog product"), "nginx");
  for (const field of [version, edition, build]) expect(field).toHaveValue("");
});

it.each([
  { state: "reported", label: "Example Model 22", description: undefined },
  { state: "unidentified", label: null, description: "Example · Access point" },
] as const)("shows $state hardware without a support claim", async (answer) => {
  identity = { ...identity, hardware: { ...identity.hardware, ...answer, suggestions: [], suggestion_state: "empty",
    shown: answer.label ? { label: answer.label, state: "reported", target: { label: answer.label, product_id: null }, source: "mdns.device" }
      : { label: "Example", state: "description", source: "adapter", target: null } } };
  await open(device);
  expect(screen.getByRole("button", { name: `Device ${answer.label ?? "Example"}` })).toBeVisible();
  if (answer.label) expect(screen.getByText(/what the device says/)).toBeVisible();
  else expect(screen.queryByRole("button", { name: /Reject/ })).toBeNull();
  expect(screen.queryByText(/Accepted|Support unknown|Not in catalog/)).toBeNull();
});

it("distinguishes a corroborated appliance name from a catalog product", async () => {
  identity = { ...identity, hardware: {
    ...identity.hardware, state: "accepted", source: "observed", label: "Gaggenau GT42",
    shown: { label: "Gaggenau GT42", state: "accepted", source: "dns.reverse", target: { product_id: null, label: "Gaggenau GT42" } },
    product_id: null, suggestions: [], suggestion_state: "empty",
    evidence: { state: "fresh", source: "dns.reverse", observed_at: "2026-01-01T12:00:00Z",
      appliance: { maker: "Gaggenau", model: "GT42", matched_mac: true } },
  } };
  await open(device, technical);
  expect(screen.getByRole("button", { name: "Device Gaggenau GT42" })).toBeVisible();
  expect(screen.getByText(/Reported by device/)).toBeVisible();
  expect(screen.getByText(/matching MAC/)).toBeVisible();
  expect(screen.queryByText(/Support unknown|Support ended/)).toBeNull();
  await click("Wrong");
  expect(posted()).toMatchObject({ action: "reject", label: "Gaggenau GT42" });
});

it("opens one row at a time by keyboard and keeps a draft across collapse and row switches", async () => {
  await open();
  const button = screen.getByRole("button", { name: device, expanded: false });
  expect(screen.queryByRole("button", { name: "Correct" })).toBeNull();
  expect(screen.queryByText(/Conflicting|Accepted|Observed|Suggestion|Unidentified|Not in catalog/i)).toBeNull();
  button.focus();
  await user.keyboard("{Enter}");
  expect(button).toHaveAttribute("aria-expanded", "true");
  await click("Choose another");
  await user.type(screen.getByRole("searchbox"), "example");
  await user.click(button);
  expect(screen.queryByRole("searchbox")).toBeNull();
  const osButton = screen.getByRole("button", { name: os });
  await user.click(osButton);
  expect(button).toHaveAttribute("aria-expanded", "false");
  await user.click(button);
  expect(osButton).toHaveAttribute("aria-expanded", "false");
  expect(screen.getByRole("searchbox")).toHaveValue("example");
});

it("rejects the shown target even when a different suggestion comes first", async () => {
  const first = identity.hardware.suggestions[0];
  identity = { ...identity, hardware: { ...identity.hardware, suggestion_state: "conflicting",
    suggestions: [{ ...first, label: "Other", product_id: "other" }, first] } };
  await open(device);
  expect(screen.queryByText(/Other$|Conflicting evidence/)).toBeNull();
  await click("Wrong");
  expect(posted()).toMatchObject({ action: "reject", product_id: first.product_id });
});

it("clears an explicit unknown through the decision that set it", async () => {
  identity = identityCase("unknown-hides-suggestions");
  await open(device);
  expect(screen.getByText("You marked this as unknown.")).toBeVisible();
  await user.click(screen.getByRole("button", { name: /^Undo Unknown/ }));
  expect(posted()).toEqual({ action: "revoke", supersedes: identity.hardware.decision_ids });
});
