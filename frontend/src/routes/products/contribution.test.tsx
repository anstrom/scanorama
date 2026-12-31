import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import report from "../../../../test/fixtures/localrules/contribution.json";
import preview from "../../../../test/fixtures/localrules/preview.json";
import { ApiError } from "../../api/errors";
import { renderWithRouter } from "../../test/utils";
import { Contribution } from "./contribution";

const { hook, submit } = vi.hoisted(() => ({ hook: vi.fn(), submit: vi.fn() }));
vi.mock("../../api/hooks/use-rule-contribution", () => ({ useRuleContribution: hook }));

const request = {
  target: preview.target.host_id, kind: "hardware", vendor: "Example Labs",
  product: "Orbit R9", confirmed_public_identity: true,
};
const names = ["Example Labs", "Orbit R9"];
// The recorded report covers the export. Replay the two local-name cases
// from TestRuleContributionNamesOfHosts before releasing that same export.
const refused = {
  ...report, decision: "keep-local", export: undefined, impact: undefined, product_id: undefined,
  local_names: names, privacy: "No files exported.", reason: "These names also match hosts.",
};

function setupDefaultMocks() {
  vi.resetAllMocks();
  hook.mockReturnValue({ mutateAsync: submit, isPending: false });
  submit.mockResolvedValue(report);
}
beforeEach(setupDefaultMocks);

const button = (name: string) => screen.getByRole("button", { name });
const acknowledge = () => button("I confirm these names are public");
async function start() {
  const user = userEvent.setup();
  await renderWithRouter(<Contribution hostId={request.target} />);
  await user.type(screen.getByLabelText("Public vendor name"), request.vendor);
  await user.type(screen.getByLabelText("Public product name"), request.product);
  expect(button("Preview contribution")).toBeDisabled();
  await user.click(screen.getByRole("checkbox"));
  await user.click(button("Preview contribution"));
  return user;
}

it("asks again for a changed list and copies exactly the export", async () => {
  const changed = ["Orbit R9"];
  submit.mockResolvedValueOnce(refused)
    .mockResolvedValueOnce({ ...refused, local_names: changed })
    .mockResolvedValueOnce({ ...report, local_names: changed });
  const user = await start();
  expect(submit).toHaveBeenCalledExactlyOnceWith(request);
  expect(screen.getByText(/will become public/)).toBeVisible();
  const displayed = () => within(screen.getByRole("list")).getAllByRole("listitem").map((li) => li.textContent);
  expect(displayed()).toEqual(names);
  expect(screen.queryByText("Copy public draft")).toBeNull();
  await user.click(acknowledge());
  expect(submit).toHaveBeenCalledTimes(2);
  expect(submit).toHaveBeenLastCalledWith({ ...request, acknowledged_names: names });
  expect(screen.getByRole("alert")).toHaveTextContent("changed");
  expect(displayed()).toEqual(changed);
  expect(screen.queryByText("Copy public draft")).toBeNull();
  await user.click(acknowledge());
  expect(submit).toHaveBeenLastCalledWith({ ...request, acknowledged_names: changed });
  expect(screen.getByLabelText("Proposed changes").textContent).toBe(report.export.diff);
  const announcement = screen.getByRole("status");
  expect(announcement).toHaveTextContent("Public draft ready.");
  expect(announcement).toHaveFocus();
  expect(announcement).not.toContainElement(screen.getByLabelText("Proposed changes"));
  await user.tab();
  expect(screen.getByLabelText("Proposed changes")).toHaveFocus();
  expect(screen.getByText("Local impact across 7 hosts")).toBeVisible();
  expect(screen.queryByText("I confirm these names are public")).toBeNull();
  const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
  await user.click(button("Copy public draft"));
  expect(copy).toHaveBeenCalledExactlyOnceWith(JSON.stringify(report.export, null, 2));
  expect(screen.getByText("Public draft copied.")).toHaveAttribute("role", "status");
});

it("drops the old confirmation and draft when input changes", async () => {
  const user = await start();
  expect(button("Copy public draft")).toBeVisible();
  await user.selectOptions(screen.getByLabelText("Product kind"), "os");
  expect(screen.queryByText("Copy public draft")).toBeNull();
  expect(button("Preview contribution")).toBeDisabled();
  expect(screen.getByRole("checkbox")).not.toBeChecked();
});

it("withholds an export for unconfirmed names, even if returned together", async () => {
  submit.mockResolvedValueOnce({ ...report, local_names: names });
  const user = await start();
  expect(screen.queryByText("Copy public draft")).toBeNull();
  await user.type(screen.getByLabelText("Public product name"), "X");
  expect(screen.queryByRole("list")).toBeNull();
  expect(submit).toHaveBeenCalledOnce();
});

it("reports a refusal with no matching names and no export", async () => {
  submit.mockResolvedValueOnce({ ...refused, local_names: [], missing_evidence: "Draft again without acknowledged names." });
  await start();
  expect(screen.getByText("Draft again without acknowledged names.")).toBeVisible();
  expect(screen.queryByText("Copy public draft")).toBeNull();
  expect(screen.queryByText("I confirm these names are public")).toBeNull();
});

it("keeps names for retry after a failed request", async () => {
  submit.mockRejectedValueOnce(new ApiError(503, {}));
  await start();
  expect(screen.getByRole("alert")).toHaveTextContent(/Try again later/);
  expect(screen.getByLabelText("Public product name")).toHaveValue(request.product);
  expect(button("Preview contribution")).toBeEnabled();
});

it("disables input while waiting for the report", async () => {
  hook.mockReturnValue({ mutateAsync: submit, isPending: true });
  await renderWithRouter(<Contribution hostId={request.target} />);
  expect(screen.getByLabelText("Public vendor name")).toBeDisabled();
  expect(button("Preview contribution")).toBeDisabled();
});

it("sends one acknowledgment for two clicks before React renders", async () => {
  submit.mockResolvedValueOnce(refused);
  await start();
  const confirm = acknowledge();
  await act(async () => {
    confirm.click();
    confirm.click();
  });
  expect(submit).toHaveBeenCalledTimes(2);
  expect(submit).toHaveBeenLastCalledWith({ ...request, acknowledged_names: names });
});
