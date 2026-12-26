import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { createQueryWrapper, renderWithRouter } from "../test/utils";
import { ProfilesPage } from "./profiles";

const { get, fetchApi } = vi.hoisted(() => ({ get: vi.fn(), fetchApi: vi.fn() }));
vi.mock("../api/client", () => ({ api: { GET: get }, apiFetch: fetchApi }));
vi.mock("../lib/permissions", () => ({ useCan: () => true }));

// Closing the original and opening its clone are two navigations in a row.
it("opens a clone in the editor", async () => {
  const profiles = [{ id: "lab", name: "Lab", scan_type: "connect", ports: "22" }];
  const ok = (data: unknown) => ({ data, response: new Response() });
  get.mockImplementation(async (path: string, options?: { params: { path?: { profileId: string } } }) => {
    if (path === "/profiles") {
      return ok({ data: [...profiles], pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 } });
    }
    return ok(profiles.find((p) => p.id === options?.params.path?.profileId));
  });
  fetchApi.mockImplementation(async (path: string) => {
    if (!path.endsWith("/profiles/lab/clone")) return Response.json({});
    const clone = { ...profiles[0]!, id: "lab-copy", name: "Lab (copy)" };
    profiles.push(clone);
    return Response.json(clone);
  });

  const { Wrapper } = createQueryWrapper();
  await renderWithRouter(<Wrapper><ProfilesPage /></Wrapper>, { path: "/profiles" });
  const user = userEvent.setup();
  await user.click(await screen.findByText("Lab"));
  const drawer = () => screen.findByRole("dialog", { name: "Profile details" });
  await user.click(within(await drawer()).getByRole("button", { name: "Clone" }));
  await user.keyboard("{Enter}");

  const editor = await screen.findByRole("dialog", { name: /edit profile/i });
  expect(within(editor).getByDisplayValue("Lab (copy)")).toBeInTheDocument();
  expect(await drawer()).toHaveTextContent("Lab (copy)");
});
