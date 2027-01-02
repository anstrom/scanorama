import { waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";

vi.mock("../client", () => import("../../test/api"));
import { api } from "../../test/api";
import { useSignInSettings, useTestSignInConnection } from "./use-sign-in-settings";

const ok = (data: unknown) => Promise.resolve({ data, response: new Response() });

beforeEach(() => vi.resetAllMocks());

it("loads the settings, then shows the POST result without a second GET", async () => {
  api.GET.mockReturnValue(ok({ auth_required: true, connection: { state: "unchecked" } }));
  const connection = { state: "unreachable", reason: "No answer for the signing keys." };
  api.POST.mockReturnValue(ok(connection));
  const { result, actHook } = renderHookWithQuery(() => ({
    settings: useSignInSettings(), test: useTestSignInConnection(),
  }));
  expect(result.current.settings.isLoading).toBe(true);
  await waitFor(() => expect(result.current.settings.data?.auth_required).toBe(true));
  const { signal } = new AbortController();
  await actHook(async () => { await result.current.test.mutateAsync(signal); });
  await waitFor(() => expect(result.current.settings.data?.connection).toEqual(connection));
  expect(api.GET).toHaveBeenCalledExactlyOnceWith("/admin/sign-in", { signal: expect.any(AbortSignal) });
  expect(api.POST).toHaveBeenCalledExactlyOnceWith("/admin/sign-in/test", { signal });
});

it("surfaces a failed settings request", async () => {
  api.GET.mockResolvedValue({ error: { message: "Access denied" }, response: new Response(null, { status: 403 }) });
  const { result } = renderHookWithQuery(useSignInSettings);
  await waitFor(() => expect(result.current.error?.message).toBe("Access denied"));
});

it("surfaces rate limiting without changing the last provider result", async () => {
  const connection = { state: "connected" };
  api.GET.mockReturnValue(ok({ connection }));
  api.POST.mockResolvedValue({ error: { message: "Try again later" }, response: new Response(null, { status: 429 }) });
  const { result, actHook } = renderHookWithQuery(() => ({
    settings: useSignInSettings(), test: useTestSignInConnection(),
  }));
  await waitFor(() => expect(result.current.settings.data?.connection).toEqual(connection));
  actHook(() => result.current.test.mutate(new AbortController().signal));
  await waitFor(() => expect(result.current.test.error?.message).toBe("Try again later"));
  expect(result.current.settings.data?.connection).toEqual(connection);
});
