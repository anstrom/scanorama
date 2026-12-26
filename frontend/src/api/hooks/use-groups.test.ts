import { waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { apiFetch } from "../client";
import { useAddHostsToGroup, useGroupMembers, useRemoveHostsFromGroup } from "./use-groups";

vi.mock("../client", () => ({ apiFetch: vi.fn() }));

it("sends the group member search with the requested page", async () => {
  vi.mocked(apiFetch).mockResolvedValueOnce(
    Response.json({ data: [], pagination: { total: 0, total_pages: 0 } }),
  );
  const { result } = renderHookWithQuery(() =>
    useGroupMembers("g1", { page: 2, page_size: 10, search: "switch & router" }),
  );

  await waitFor(() => expect(result.current.isSuccess).toBe(true));
  const [url] = vi.mocked(apiFetch).mock.calls[0];
  const request = new URL(url, "http://localhost");
  expect(request.pathname).toMatch(/\/groups\/g1\/hosts$/);
  expect(Object.fromEntries(request.searchParams)).toEqual({
    page: "2",
    page_size: "10",
    search: "switch & router",
  });
});

// A host deleted elsewhere makes a member change a 404: the lists still showing
// it have to be read again.
it.each([
  ["a removal", useRemoveHostsFromGroup],
  ["an add", useAddHostsToGroup],
])("refetches after %s the server refuses", async (_name, useMemberChange) => {
  vi.mocked(apiFetch).mockResolvedValueOnce(
    Response.json({ message: "host with ID h1 not found" }, { status: 404 }),
  );
  const { result, queryClient } = renderHookWithQuery(() => useMemberChange());
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");

  await expect(
    result.current.mutateAsync({ groupId: "g1", hostIds: ["h1"] }),
  ).rejects.toThrow("host with ID h1 not found");

  expect(invalidate.mock.calls.map(([filters]) => filters?.queryKey)).toEqual([
    ["groups", "g1"],
    ["groups"],
    ["hosts"],
  ]);
});
