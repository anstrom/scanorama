import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, it, expect, vi } from "vitest";
import { createQueryWrapper, renderWithRouter } from "../test/utils";
import { OnboardingWizard } from "./onboarding-wizard";
import { api } from "../test/api";

vi.mock("../api/client", () => import("../test/api"));
const { GET: get, POST: post } = api;
vi.mock("../lib/auth", () => ({ useAuth: () => ({ authRequired: false }) }));
vi.mock("../lib/permissions", () => ({ useCan: () => true }));

afterEach(() => vi.unstubAllGlobals());

it("finishes onboarding after the network list refreshes", async () => {
  vi.stubGlobal("localStorage", { getItem: () => null, setItem: vi.fn() });
  let created = false;
  let started = false;
  const network = { id: "saved-network", name: "Office LAN", cidr: "192.0.2.0/24", discovery_method: "arp" };
  const job = { id: "first-discovery", status: "completed", hosts_found: 3 };
  const ok = (data: unknown) => ({ data, response: new Response() });
  get.mockImplementation(async (path: string) => {
    if (path === "/networks") {
      return ok({ data: created ? [network] : [], pagination: { total_items: Number(created) } });
    }
    if (path === "/discovery") {
      return ok({ data: started ? [job] : [] });
    }
    throw new Error(`Unexpected GET ${path}`);
  });
  post.mockImplementation(async (path: string) => {
    if (path === "/networks") {
      created = true;
      return ok(network);
    }
    if (path === "/networks/saved-network/discover") {
      started = true;
      return ok({ ...job, status: "running" });
    }
    throw new Error(`Unexpected POST ${path}`);
  });

  const { Wrapper, queryClient } = createQueryWrapper();
  await renderWithRouter(<Wrapper><OnboardingWizard /></Wrapper>);
  const user = userEvent.setup();
  await user.type(await screen.findByPlaceholderText("Office LAN"), network.name);
  await user.type(screen.getByPlaceholderText("192.168.1.0/24"), network.cidr);
  await user.selectOptions(screen.getByLabelText("Select discovery method"), "arp");
  await user.click(screen.getByRole("button", { name: "Add network" }));

  expect(post).toHaveBeenCalledWith("/networks", {
    body: expect.objectContaining({ cidr: network.cidr, discovery_method: "arp" }),
  });
  await waitFor(() => expect(queryClient.getQueriesData({ queryKey: ["networks"] })).toEqual(
    expect.arrayContaining([[expect.any(Array), expect.objectContaining({ pagination: { total_items: 1 } })]]),
  ));
  await user.click(await screen.findByRole("button", { name: "Start discovery scan" }));
  expect(post).toHaveBeenCalledWith("/networks/saved-network/discover");
  await user.click(await screen.findByRole("button", { name: "View results" }));
  expect(screen.getByText("Step 3 of 3")).toBeInTheDocument();
  expect(screen.getByRole("heading", { name: "Review results" })).toBeInTheDocument();
  expect(screen.getByText("3", { exact: true })).toBeInTheDocument();
});
