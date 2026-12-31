import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { createQueryWrapper, renderWithRouter } from "../../test/utils";
import { HostDetailPanel } from "./host-detail-panel";
import { api } from "../../test/api";

// Real hooks and query cache over a stubbed client: what is under test is how
// the tag input, the pending save and the cached host work together.
const { apiFetch } = vi.hoisted(() => ({ apiFetch: vi.fn() }));
vi.mock("../../api/hooks/use-host-decisions", () => ({
  useDecideIdentity: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("../../api/client", async () => ({
  ...(await import("../../test/api")),
  apiFetch,
}));
const { GET: get } = api;
vi.mock("../../lib/permissions", () => ({ useCan: () => true }));

const HOST_ID = "00000000-0000-4000-8000-000000000001";
const TOO_LONG = "tag 3 exceeds maximum length of 50 characters";

/** The host as stored on the server. */
let stored: { id: string; ip_address: string; tags: string[] };
/** Answers host detail requests; replaced to hold back or fail a refetch. */
let answerHost: () => Promise<unknown>;

const found = (data: unknown) => ({ data, response: new Response() });
const saved = (tags: string[]) => {
  stored = { ...stored, tags };
  return Response.json(stored);
};
const refused = () =>
  Response.json({ error: "Bad Request", message: TOO_LONG }, { status: 400 });

const sentTags = () =>
  apiFetch.mock.calls.map(([, init]) => JSON.parse(init.body as string).tags);

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => { resolve = res; });
  return { promise, resolve };
}

function Page() {
  const [open, setOpen] = useState(true);
  return open ? (
    <HostDetailPanel
      host={{ id: HOST_ID }}
      onClose={() => setOpen(false)}
      onScan={vi.fn()}
      allTags={[]}
      onTagFilter={vi.fn()}
      allGroups={[]}
    />
  ) : (
    <button onClick={() => setOpen(true)}>Reopen host</button>
  );
}

async function openPanel() {
  const { Wrapper, queryClient } = createQueryWrapper();
  await renderWithRouter(<Wrapper><Page /></Wrapper>);
  await userEvent.click(await screen.findByRole("button", { name: /Notes, tags/ }));
  await screen.findByLabelText('Remove tag "prod"');
  return { user: userEvent.setup(), queryClient };
}

const tagSection = () =>
  within(screen.getByRole("heading", { name: "Tags" }).closest("section")!);
const tagInput = () => tagSection().getByRole("textbox");
const shownTags = () =>
  tagSection()
    .queryAllByLabelText(/^Remove tag/)
    .map((b) => b.getAttribute("aria-label")!.replace(/^Remove tag "(.*)"$/, "$1"));

beforeEach(() => {
  vi.clearAllMocks();
  stored = { id: HOST_ID, ip_address: "192.0.2.1", tags: ["prod"] };
  answerHost = async () => found(stored);
  get.mockImplementation((path: string) =>
    path === `/hosts/${HOST_ID}` ? answerHost() : Promise.resolve(found(undefined)),
  );
});

it("keeps a saved tag when the next one is refused before the host is refetched", async () => {
  const { user } = await openPanel();
  answerHost = () => new Promise(() => {}); // the refetch does not land

  apiFetch.mockImplementationOnce(async () => saved(["prod", "web"]));
  await user.type(tagInput(), "web{Enter}");
  await waitFor(() => expect(stored.tags).toEqual(["prod", "web"]));

  apiFetch.mockImplementationOnce(async () => refused());
  await user.type(tagInput(), "refused{Enter}");
  expect(await tagSection().findByRole("alert")).toHaveTextContent(TOO_LONG);
  expect(shownTags()).toEqual(["prod", "web"]);

  apiFetch.mockImplementationOnce(async () => saved(["prod", "web", "db"]));
  await user.clear(tagInput());
  await user.type(tagInput(), "db{Enter}");
  await waitFor(() => expect(sentTags()).toHaveLength(3));
  expect(sentTags()[2]).toEqual(["prod", "web", "db"]);
});

it("shows a tag change made elsewhere after a save and bases the next edit on it", async () => {
  const { user, queryClient } = await openPanel();
  apiFetch.mockImplementationOnce(async () => saved(["prod", "web"]));
  await user.type(tagInput(), "web{Enter}");
  await waitFor(() => expect(shownTags()).toEqual(["prod", "web"]));

  stored = { ...stored, tags: ["prod", "web", "other"] };
  await act(() => queryClient.invalidateQueries({ queryKey: ["hosts"] }));
  await waitFor(() => expect(shownTags()).toEqual(["prod", "web", "other"]));

  apiFetch.mockImplementationOnce(async () => saved(["web", "other"]));
  await user.click(tagSection().getByLabelText('Remove tag "prod"'));
  await waitFor(() => expect(sentTags()).toHaveLength(2));
  expect(sentTags()[1]).toEqual(["web", "other"]);
});

it.each([
  ["closing and reopening the section", async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole("button", { name: /Notes, tags/ }));
    expect(screen.queryByRole("heading", { name: "Tags" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Notes, tags/ }));
  }],
  ["closing and reopening the host", async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(screen.getByRole("button", { name: /close/i }));
    await user.click(screen.getByRole("button", { name: "Reopen host" }));
    await user.click(await screen.findByRole("button", { name: /Notes, tags/ }));
    await screen.findByRole("heading", { name: "Tags" });
    await tagSection().findByRole("textbox");
  }],
])("does not start a second save after %s while the first is running", async (_name, remount) => {
  const { user } = await openPanel();
  const put = deferred<Response>();
  apiFetch.mockImplementationOnce(() => put.promise);
  await user.type(tagInput(), "web{Enter}");
  await remount(user);
  expect(shownTags()).toEqual(["prod", "web"]);

  await user.type(tagInput(), "db{Enter}");
  expect(apiFetch).toHaveBeenCalledTimes(1);
  expect(tagInput()).toHaveValue("db");
  expect(tagSection().getByRole("alert")).toHaveTextContent("Still saving");

  await act(async () => put.resolve(saved(["prod", "web"])));
  await waitFor(() => expect(tagSection().queryByRole("alert")).not.toBeInTheDocument());

  apiFetch.mockImplementationOnce(async () => saved(["prod", "web", "db"]));
  await user.type(tagInput(), "{Enter}");
  await waitFor(() => expect(sentTags()).toHaveLength(2));
  expect(sentTags()[1]).toEqual(["prod", "web", "db"]);
});
