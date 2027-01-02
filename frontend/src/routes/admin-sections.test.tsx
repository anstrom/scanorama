import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createHashHistory, createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { createQueryWrapper } from "../test/utils";

/** Every connection the log viewer opened, and whether it is still open. */
const connections = vi.hoisted(() => [] as { url: string; open: boolean }[]);
vi.mock("../lib/ws", () => ({
  WsManager: class {
    private connection: { url: string; open: boolean };
    constructor(url: string) {
      this.connection = { url, open: false };
      connections.push(this.connection);
    }
    connect() {
      this.connection.open = true;
    }
    disconnect() {
      this.connection.open = false;
    }
    on() {
      return () => {};
    }
    onStatusChange() {
      return () => {};
    }
  },
}));
vi.mock("../lib/use-ws", () => ({
  useWs: () => ({ manager: null, status: "connected" }),
  useWsStatus: () => "connected",
}));
vi.mock("../api/client", () => import("../test/api"));
vi.mock("../components/onboarding-wizard", () => ({ OnboardingWizard: () => null }));
vi.mock("../components/sign-in-modal", () => ({ SignInModal: () => null }));

import { api, apiFetch } from "../test/api";
import { router } from "../router";
import { markAuthRequired, markSessionKnown, markSignedIn, resetAuthForTests, type SessionUser } from "../lib/auth";

const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response: new Response() });

const noPages = { page: 1, page_size: 50, total_items: 1, total_pages: 1 };
let snmpCredentials: unknown[];

function answer(path: string) {
  switch (path) {
    case "/admin/status":
      return ok({ admin_status: "active" });
    case "/admin/sign-in":
      return ok({ auth_required: true, single_sign_on: { enabled: false, role_claim: "roles" }, roles: [] });
    case "/admin/workers":
      return ok({ workers: [], queue_size: 0 });
    case "/admin/snmp/credentials":
      return ok({ credentials: snmpCredentials });
    case "/admin/logs":
      return ok({
        data: [{ time: "2026-01-01T00:00:00Z", level: "info", message: "example entry" }],
        pagination: noPages,
      });
    case "/webhooks":
      return ok({ webhooks: [] });
    case "/apikeys":
      return ok({ keys: [], config_key_count: 1 });
    case "/auth/sessions":
      return ok({ sessions: [{ id: "s1", display_name: "Grace Example", auth_method: "oidc", role: "operator" }] });
    default:
      return ok({});
  }
}

const requested = () => [...api.GET.mock.calls, ...apiFetch.mock.calls].map(([path]) => String(path));

beforeEach(() => {
  vi.clearAllMocks();
  connections.length = 0;
  snmpCredentials = [];
  api.GET.mockImplementation(answer);
  apiFetch.mockImplementation(async () =>
    Response.json({
      settings: [
        { key: "smartscan.full_tcp_cooldown_days", value: "30", type: "int", description: "" },
        { key: "retention.max_scan_history", value: "0", type: "int", description: "" },
      ],
    }),
  );
  resetAuthForTests();
  markSessionKnown();
});

const signInAs = (role?: SessionUser["role"]) =>
  markSignedIn({ display_name: "Ada", auth_method: role ? "oidc" : "api_key", role });

async function open(url: string) {
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: [url] }),
  });
  await act(async () => {
    render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  });
  // The phone menu is a closed dialog, which jsdom shows; use the desktop one.
  const sidebar = document.querySelector("aside")!;
  const sections = () => {
    const group = within(sidebar).queryByRole("group", { name: "Admin sections" });
    return group ? within(group).getAllByRole("link").map((a) => a.textContent) : [];
  };
  const goTo = (name: string) => userEvent.click(within(sidebar).getByRole("link", { name }));
  return { router: testRouter, sidebar, sections, goTo, path: () => testRouter.state.location.pathname };
}

const title = () => screen.getByRole("heading", { level: 1 }).textContent;

describe("Admin addresses", () => {
  it.each([
    ["/admin", "Status", "System Status"],
    ["/admin/sign-in", "Sign-in", "Single sign-on setup instructions"],
    ["/admin/sessions", "Sessions", "Grace Example"],
    ["/admin/api-keys", "API keys", /No API keys in the database/],
    ["/admin/webhooks", "Webhooks", /No webhook endpoints configured/],
    ["/admin/logs", "Logs", "example entry"],
  ])("opens %s directly", async (url, section, content) => {
    signInAs("admin");
    const { sidebar } = await open(url);
    expect(await screen.findByText(content)).toBeInTheDocument();
    expect(title()).toBe(`Admin / ${section}`);
    expect(within(sidebar).getByRole("link", { current: "page" })).toHaveAttribute("href", `#${url}`);
  });

  it("opens Status with g a", async () => {
    const { path } = await open("/groups");
    fireEvent.keyDown(document.body, { key: "g" });
    fireEvent.keyDown(document.body, { key: "a" });
    expect(await screen.findByText("System Status")).toBeInTheDocument();
    expect(path()).toBe("/admin");
  });

  it("shows every group of settings at once, outside Admin", async () => {
    const { sidebar } = await open("/settings");
    expect(title()).toBe("Settings");
    expect(within(sidebar).getByRole("link", { current: "page" })).toHaveAccessibleName("Settings");
    expect(within(sidebar).queryByRole("group", { name: "Admin sections" })).toBeNull();
    expect(await screen.findByRole("heading", { name: "Scanning" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Data retention" })).toBeInTheDocument();
  });
});

describe("Admin access", () => {
  const ALL = ["Sign-in", "Sessions", "API keys", "Webhooks", "Logs"];

  it.each([
    ["an admin", () => signInAs("admin"), ALL],
    ["an API key session missing its role", () => signInAs(undefined), []],
    ["a server without sign-in", () => {}, ALL.filter((s) => s !== "Sessions")],
    ["an operator", () => signInAs("operator"), []],
    ["a reader", () => signInAs("readonly"), []],
  ])("lists the sections for %s", async (_who, signIn, expected) => {
    signIn();
    const { sections } = await open("/admin");
    expect(sections()).toEqual(expected);
  });

  it.each([
    ["/admin/sign-in", "Sign-in", "/admin/sign-in"],
    ["/admin/sessions", "Sessions", "/auth/sessions"],
    ["/admin/api-keys", "API keys", "/apikeys"],
    ["/admin/webhooks", "Webhooks", "/webhooks"],
    ["/admin/logs", "Logs", "/admin/logs"],
  ])("explains %s to a reader without requesting it", async (url, section, apiPath) => {
    signInAs("readonly");
    await open(url);
    expect(screen.getByText(`Only admins can open ${section}. Your role does not include it.`)).toBeVisible();
    expect(title()).toBe(`Admin / ${section}`);
    expect(requested()).not.toContain(apiPath);
    expect(requested()).not.toContain("/admin/snmp/credentials");
    expect(connections).toEqual([]);
  });

  it("explains Sessions on a server without sign-in", async () => {
    await open("/admin/sessions");
    expect(screen.getByText(/does not require sign-in/)).toBeVisible();
    expect(requested()).not.toContain("/auth/sessions");
  });

  it("keeps a section closed behind the sign-in prompt after a reader signs out", async () => {
    signInAs("readonly");
    await open("/admin/logs");
    act(() => markAuthRequired());
    expect(screen.getByText(/Only admins can open Logs/)).toBeInTheDocument();
    expect(requested()).not.toContain("/admin/logs");
    expect(connections).toEqual([]);
  });

  it("does not claim that sign-in is off while the sign-in prompt is open", async () => {
    signInAs("admin");
    await open("/admin/sessions");
    await screen.findByText("Grace Example");
    act(() => markAuthRequired());
    expect(screen.queryByText(/does not require sign-in/)).toBeNull();
  });

  it("keeps settings read-only for a reader", async () => {
    signInAs("readonly");
    await open("/settings");
    expect(await screen.findByDisplayValue("30")).toHaveAttribute("readonly");
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
  });
});

describe("SNMP credential notice", () => {
  it.each(["/admin/webhooks", "/admin/logs"])("shows on %s and leads to Status", async (url) => {
    snmpCredentials = [{ id: "c1", version: "v2c", credential_error: "Re-enter the credential" }];
    const { path } = await open(url);
    expect(await screen.findByText(/1 stored SNMP credential can't be read/)).toBeVisible();
    await userEvent.click(screen.getByRole("link", { name: "See Status" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Re-enter the credential");
    expect(path()).toBe("/admin");
    expect(screen.queryByText(/can't be read/)).toBeNull();
  });
});

describe("Leaving a section", () => {
  async function editCooldown() {
    const input = await screen.findByDisplayValue("30");
    await userEvent.clear(input);
    await userEvent.type(input, "31");
  }

  it("asks before dropping unsaved settings, and keeps them on Stay", async () => {
    const { goTo, path } = await open("/settings");
    await editCooldown();
    await goTo("Admin");
    const dialog = await screen.findByRole("dialog", { name: "Leave this page?" });
    expect(dialog).toHaveAccessibleDescription(/not saved/);

    await userEvent.click(within(dialog).getByRole("button", { name: "Stay" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Leave this page?" })).toBeNull());
    expect(path()).toBe("/settings");
    expect(screen.getByDisplayValue("31")).toBeInTheDocument();
  });

  it("goes on after Leave", async () => {
    const { goTo } = await open("/settings");
    await editCooldown();
    await goTo("Admin");
    await userEvent.click(await screen.findByRole("button", { name: "Leave" }));
    expect(await screen.findByText("System Status")).toBeInTheDocument();
    expect(title()).toBe("Admin / Status");
  });

  it("does not ask without changes, or for the section that is open", async () => {
    const { goTo } = await open("/settings");
    await editCooldown();
    await goTo("Settings");
    expect(screen.queryByRole("button", { name: "Leave" })).toBeNull();

    await userEvent.clear(screen.getByDisplayValue("31"));
    await userEvent.type(screen.getAllByRole("spinbutton")[0]!, "30");
    await goTo("Admin");
    expect(await screen.findByText("System Status")).toBeInTheDocument();
  });

  it("holds back while a webhook is created and while its secret is shown", async () => {
    let respond!: (value: unknown) => void;
    api.POST.mockReturnValue(new Promise((resolve) => (respond = resolve)));
    const { goTo, path } = await open("/admin/webhooks");
    await userEvent.click((await screen.findAllByRole("button", { name: "Add webhook" }))[0]!);
    await userEvent.type(screen.getByPlaceholderText("https://example.com/webhook"), "https://example.com/hook");
    await userEvent.click(screen.getByRole("checkbox", { name: "Scan Completed" }));
    await userEvent.click(screen.getByRole("button", { name: "Create webhook" }));

    await goTo("Settings");
    expect(await screen.findByRole("dialog", { name: "Leave this page?" })).toHaveAccessibleDescription(
      /you will not see its signing secret/,
    );
    await userEvent.click(screen.getByRole("button", { name: "Stay" }));

    await act(async () => respond({ data: { id: "w1", secret: "example-secret" }, response: new Response() }));
    expect(await screen.findByDisplayValue("example-secret")).toBeInTheDocument();
    await goTo("Settings");
    expect(await screen.findByRole("dialog", { name: "Leave this page?" })).toHaveAccessibleDescription(
      /signing secret is shown only here/,
    );
    await userEvent.click(screen.getByRole("button", { name: "Stay" }));
    expect(screen.getByDisplayValue("example-secret")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    await goTo("Settings");
    await waitFor(() => expect(path()).toBe("/settings"));
  });

  describe("with the browser's history", () => {
    const question = () => screen.queryByRole("dialog", { name: "Leave this page?" });

    /** Settings > Admin > Settings, with an unsaved change. */
    async function openInBrowser() {
      window.history.replaceState(null, "", "#/settings");
      const browserRouter = createRouter({ routeTree: router.routeTree, history: createHashHistory() });
      onTestFinished(() => browserRouter.history.destroy());
      await act(async () => {
        render(<RouterProvider router={browserRouter} />, { wrapper: createQueryWrapper().Wrapper });
      });
      await act(() => browserRouter.navigate({ to: "/admin" }));
      await act(() => browserRouter.navigate({ to: "/settings" }));
      await editCooldown();
    }

    async function press(step: "back" | "forward", hash: string) {
      act(() => window.history[step]());
      await waitFor(() => expect(window.location.hash).toBe(hash));
      await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
    }

    function expectInPlace() {
      expect(question()).toBeNull();
      expect(window.location.hash).toBe("#/settings");
      expect(window.history.state.__TSR_index).toBe(2);
      expect(screen.getByDisplayValue("31")).toBeInTheDocument();
    }

    it("stays in place after Back is pressed twice", async () => {
      await openInBrowser();
      await press("back", "#/admin");
      await press("back", "#/settings");
      await userEvent.click(screen.getByRole("button", { name: "Stay" }));
      await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
      expectInPlace();
    });

    it("drops the question after Back and Forward, and asks again on the next Back", async () => {
      await openInBrowser();
      await press("back", "#/admin");
      expect(question()).not.toBeNull();
      await press("forward", "#/settings");
      expectInPlace();

      await press("back", "#/admin");
      await userEvent.click(screen.getByRole("button", { name: "Stay" }));
      await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
      expectInPlace();
    });
  });

  it("goes on by itself when the save finishes while it asks", async () => {
    const { goTo, path } = await open("/settings");
    await editCooldown();
    const settingsAnswer = apiFetch.getMockImplementation()!;
    let saved!: (value: Response) => void;
    apiFetch.mockImplementation((url, init) =>
      init?.method === "PUT" ? new Promise((resolve) => (saved = resolve)) : settingsAnswer(url, init),
    );
    await userEvent.click(screen.getAllByRole("button", { name: "Save" })[0]!);
    await goTo("Admin");
    await screen.findByRole("dialog", { name: "Leave this page?" });
    await act(async () => saved(Response.json({ updated: true })));
    await waitFor(() => expect(path()).toBe("/admin"));
    expect(screen.queryByRole("dialog", { name: "Leave this page?" })).toBeNull();
  });

  it("closes the live log connection", async () => {
    const { goTo } = await open("/admin/logs");
    await waitFor(() => expect(connections.filter((c) => c.open)).toHaveLength(1));
    expect(connections.at(-1)!.url).toMatch(/\/ws\/logs$/);
    await goTo("Settings");
    await screen.findByRole("heading", { name: "Scanning" });
    expect(connections.filter((c) => c.open)).toEqual([]);
  });
});

it("reaches the sections from the collapsed menu", async () => {
  const { sidebar } = await open("/admin");
  await userEvent.click(within(sidebar).getByRole("button", { name: "Collapse" }));
  await userEvent.click(within(sidebar).getByRole("link", { name: "Logs" }));
  expect(await screen.findByText("example entry")).toBeInTheDocument();
});

it("reaches the sections from the phone menu", async () => {
  await open("/admin");
  const drawer = document.querySelector("dialog")!;
  drawer.close = vi.fn(); // jsdom lacks it
  fireEvent.click(within(drawer).getByText("Webhooks"));
  expect(await screen.findByText(/No webhook endpoints configured/)).toBeInTheDocument();
  expect(drawer.close).toHaveBeenCalled();
});
