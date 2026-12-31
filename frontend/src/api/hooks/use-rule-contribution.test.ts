import { expect, it, vi } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import report from "../../../../test/fixtures/localrules/contribution.json";
import preview from "../../../../test/fixtures/localrules/preview.json";
import { api } from "../../test/api";
import { useRuleContribution } from "./use-rule-contribution";

vi.mock("../client", () => import("../../test/api"));
const post = vi.mocked(api.POST);
const ok = (data: unknown) => Promise.resolve({ data, error: undefined, response: new Response() });
const fail = () => Promise.resolve({
  data: undefined, error: { message: "Unavailable" }, response: new Response(null, { status: 503 }),
});
const request = {
  kind: "hardware" as const, vendor: "Example Labs", product: "Orbit R9",
  target: preview.target.host_id, confirmed_public_identity: true,
};

it("sends only the public identity and explicitly acknowledged labels for the target", async () => {
  const { result } = renderHookWithQuery(useRuleContribution);
  for (const body of [request, { ...request, acknowledged_names: ["Orbit R9"] }]) {
    post.mockReturnValueOnce(ok(report));
    expect(await result.current.mutateAsync(body)).toEqual(report);
    expect(post).toHaveBeenLastCalledWith("/catalog/contributions/preview", { body });
  }
});

it("surfaces a failed contribution preview", async () => {
  post.mockReturnValueOnce(fail());
  const { result } = renderHookWithQuery(useRuleContribution);
  await expect(result.current.mutateAsync(request)).rejects.toMatchObject({ status: 503 });
});
