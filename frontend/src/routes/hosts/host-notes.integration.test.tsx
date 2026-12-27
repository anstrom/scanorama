import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { createQueryWrapper, renderWithRouter } from "../../test/utils";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { signOut } from "../../api/session";
import { HostDetailPanel } from "./host-detail-panel";
import { clearUnsavedNotesForTests, unsavedNotes } from "./unsaved-notes";

// Real hooks and query cache over a stubbed client that refuses a stale
// expected_notes as the API does.
const { get, put, del } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), del: vi.fn() }));
vi.mock("../../api/hooks/use-identities", () => ({
  useHostIdentities: () => ({ data: undefined, isLoading: false, isError: false }),
  useIdentityCatalog: () => ({ data: undefined, isLoading: false, isError: false }),
  useDecideIdentity: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useAddManualIdentity: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("../../api/client", () => ({
  API_BASE_URL: "/api/v1", api: { GET: get, PUT: put, DELETE: del }, apiFetch: vi.fn(),
}));
vi.mock("../../lib/permissions", () => ({ useCan: () => true }));

const HOST_ID = "00000000-0000-4000-8000-000000000001";

const OTHER_HOST_ID = "00000000-0000-4000-8000-000000000002";

/** The host the panel shows. */
let hostId = HOST_ID;
/** The notes as stored on the server; undefined for none, as the API answers. */
let stored: string | undefined;

function Page() {
  const [open, setOpen] = useState(true);
  const [, rerender] = useState(0);
  return open ? (<>
    <button onClick={() => rerender((n) => n + 1)}>Show the current host</button>
    <HostDetailPanel
      host={{ id: hostId, products: [] }}
      onClose={() => setOpen(false)}
      onScan={vi.fn()}
      allTags={[]}
      onTagFilter={vi.fn()}
      allGroups={[]}
    />
  </>
  ) : (
    <button onClick={() => setOpen(true)}>Reopen host</button>
  );
}

const section = () => within(screen.getByTestId("notes-section"));
const sent = () => put.mock.calls.map(([, init]) => init.body);

/** Opens the panel and types into the notes, which change on the server meanwhile. */
async function editWhileChanged(typed: string, changed: string | undefined) {
  const { Wrapper } = createQueryWrapper();
  await renderWithRouter(<Wrapper><Page /></Wrapper>);
  const user = userEvent.setup();
  await screen.findByTestId("notes-section");
  await user.click(await section().findByRole("button", { name: "Edit" }));
  await user.type(section().getByRole("textbox"), typed);
  stored = changed;
  return user;
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  markSignedIn({ display_name: "first" });
  clearUnsavedNotesForTests();
  hostId = HOST_ID;
  stored = "rack 4\n";
  get.mockImplementation(async (path: string) => ({
    data: path === "/hosts/{hostId}" ? { id: hostId, ip_address: "192.0.2.1", notes: stored } : undefined,
    response: new Response(),
  }));
  put.mockImplementation(async (_path: string, { body }: { body: { notes: string; expected_notes: string } }) => {
    if (body.expected_notes !== (stored ?? "")) {
      return { error: { message: "host conflict" }, response: new Response(null, { status: 409 }) };
    }
    stored = body.notes || undefined;
    return { data: {}, response: new Response() };
  });
});

it("sends the notes exactly as they were read", async () => {
  const user = await editWhileChanged("shelf 2", stored);
  await user.keyboard("{Control>}{Enter}{/Control}");
  await waitFor(() => expect(stored).toBe("rack 4\nshelf 2"));
  expect(sent()).toEqual([{ notes: "rack 4\nshelf 2", expected_notes: "rack 4\n" }]);
});

it("keeps the text on a conflict, shows the stored notes and replaces them only when asked", async () => {
  const user = await editWhileChanged("shelf 2", "rack 4\nfan replaced");
  await user.click(document.body);

  const current = await section().findByRole("group", { name: "Current text" });
  expect(current).toHaveTextContent("fan replaced");
  expect(section().getByRole("textbox")).toHaveValue("rack 4\nshelf 2");
  expect(stored).toBe("rack 4\nfan replaced");

  await user.click(section().getByRole("button", { name: "Save" }));
  await waitFor(() => expect(stored).toBe("rack 4\nshelf 2"));
  expect(sent()[1]).toEqual({ notes: "rack 4\nshelf 2", expected_notes: "rack 4\nfan replaced" });
  await waitFor(() => expect(section().queryByRole("textbox")).not.toBeInTheDocument());
});

it("brings the text back when the panel was closed before the conflict was known", async () => {
  const user = await editWhileChanged("shelf 2", undefined);
  await user.click(screen.getByRole("button", { name: /close/i }));
  await waitFor(() => expect(unsavedNotes(HOST_ID)).toBeDefined());
  expect(stored).toBeUndefined();

  await user.click(screen.getByRole("button", { name: "Reopen host" }));
  await screen.findByTestId("notes-section");
  expect(await section().findByRole("textbox")).toHaveValue("rack 4\nshelf 2");
  expect(await section().findByRole("group", { name: "Current text" })).toHaveTextContent("Empty");
  expect(section().getByRole("textbox")).not.toHaveFocus();

  await user.click(section().getByRole("button", { name: "Save" }));
  await waitFor(() => expect(stored).toBe("rack 4\nshelf 2"));
  await waitFor(() => expect(unsavedNotes(HOST_ID)).toBeUndefined());
});

/** The first user signs out and someone else signs in, without a page load. */
function changeUser() {
  act(() => markAuthRequired());
  act(() => markSignedIn({ display_name: "second" }));
}

/** Holds back the answer to the next save; the returned function gives it. */
function holdSave() {
  let answer!: (value: unknown) => void;
  put.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
  return (status: number) =>
    act(async () =>
      answer({
        data: status === 200 ? {} : undefined,
        error: status === 200 ? undefined : { message: "refused" },
        response: new Response(null, { status }),
      }),
    );
}

async function reopen(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("button", { name: "Reopen host" }));
  await screen.findByTestId("notes-section");
  await section().findByRole("button", { name: "Edit" });
}

it.each(["before", "during"])("security fix: keeps notes refused %s an unreachable sign-out", async (when) => {
  const user = await editWhileChanged("shelf 2", undefined);
  const answer = holdSave();
  await close(user);
  if (when === "before") await answer(409);

  let fail!: (error: Error) => void;
  del.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)));
  let pending!: ReturnType<typeof signOut>;
  act(() => { pending = signOut(); });
  if (when === "during") await answer(409);
  await act(async () => {
    fail(new TypeError("unreachable"));
    expect(await pending).toMatchObject({ ok: false, signedOut: false });
  });

  expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nshelf 2");
  await user.click(screen.getByRole("button", { name: "Reopen host" }));
  await screen.findByTestId("notes-section");
  expect(await section().findByRole("textbox")).toHaveValue("rack 4\nshelf 2");
});

it("drops a failed draft when someone else signs in", async () => {
  const user = await editWhileChanged("private", undefined);
  await user.click(screen.getByRole("button", { name: /close/i }));
  await waitFor(() => expect(unsavedNotes(HOST_ID)).toBeDefined());

  changeUser();
  await reopen(user);
  expect(section().queryByRole("textbox")).not.toBeInTheDocument();
  expect(section().getByText("No notes.")).toBeInTheDocument();
  expect(put).toHaveBeenCalledTimes(1);
});

it.each([
  ["an unsaved text", false],
  ["a conflict", true],
])("closes an open editor with %s when someone else signs in", async (_name, conflict) => {
  const user = await editWhileChanged("private", "edited");
  if (conflict) {
    await user.click(document.body);
    await section().findByRole("group", { name: "Current text" });
  }
  put.mockClear();

  changeUser();
  expect(section().queryByRole("textbox")).not.toBeInTheDocument();
  await user.click(section().getByRole("button", { name: "Edit" }));
  expect(section().getByRole("textbox")).not.toHaveDisplayValue(/private/);
  await user.click(document.body);
  expect(put).not.toHaveBeenCalled();
});

it.each([409, 500])("ignores a %s for a save from before someone else signed in", async (status) => {
  const user = await editWhileChanged("private", undefined);
  const answer = holdSave();
  await user.click(screen.getByRole("button", { name: /close/i }));
  changeUser();
  await answer(status);

  expect(unsavedNotes(HOST_ID)).toBeUndefined();
  expect(screen.queryByText(/Notes were not saved/)).not.toBeInTheDocument();
  await reopen(user);
  expect(section().queryByRole("textbox")).not.toBeInTheDocument();
});

it.each([200, 409])("keeps the next user's draft when an earlier save is answered with %s", async (status) => {
  const user = await editWhileChanged("private", undefined);
  const answer = holdSave();
  await user.click(screen.getByRole("button", { name: /close/i }));
  changeUser();

  await reopen(user);
  await user.click(section().getByRole("button", { name: "Edit" }));
  await user.type(section().getByRole("textbox"), "mine");
  stored = "edited";
  await user.click(screen.getByRole("button", { name: /close/i }));
  await waitFor(() => expect(unsavedNotes(HOST_ID)?.text).toMatch(/mine$/));
  const draft = unsavedNotes(HOST_ID);

  await answer(status);
  expect(unsavedNotes(HOST_ID)).toEqual(draft);
  expect(screen.queryByText("Notes updated.")).not.toBeInTheDocument();
});

it("does not carry text over to another host, and keeps a late failure with its own", async () => {
  const user = await editWhileChanged("for the first", undefined);
  const answer = holdSave();
  hostId = OTHER_HOST_ID;
  await user.click(screen.getByRole("button", { name: "Show the current host" }));
  await screen.findByTestId("notes-section");
  expect(await section().findByRole("button", { name: "Edit" })).toBeInTheDocument();
  expect(section().queryByRole("textbox")).not.toBeInTheDocument();

  await answer(409);
  expect(put.mock.calls[0][1].params.path.hostId).toBe(HOST_ID);
  expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nfor the first");
  expect(unsavedNotes(OTHER_HOST_ID)).toBeUndefined();
  expect(section().queryByRole("textbox")).not.toBeInTheDocument();
});

const close = (user: ReturnType<typeof userEvent.setup>) =>
  user.click(screen.getByRole("button", { name: /close/i }));

/** Closes the panel on a save that is not answered yet, and opens it again. */
async function reopenWhileSaving(typed: string) {
  const user = await editWhileChanged(typed, stored);
  const answer = holdSave();
  await close(user);
  await reopen(user);
  return { user, answer };
}

/** Types into the notes and closes the panel; the save is refused. */
async function refuse(user: ReturnType<typeof userEvent.setup>, typed: string) {
  await user.click(section().getByRole("button", { name: "Edit" }));
  await user.type(section().getByRole("textbox"), typed);
  stored = "edited";
  await close(user);
  await waitFor(() => expect(unsavedNotes(HOST_ID)?.text).toBe(`rack 4\n${typed}`));
}

it.each([200, 409, 500])("keeps a later refused text when an earlier save is answered with %s", async (status) => {
  const { user, answer } = await reopenWhileSaving("A");
  await refuse(user, "B");
  await answer(status);

  expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nB");
  await user.click(screen.getByRole("button", { name: "Reopen host" }));
  await screen.findByTestId("notes-section");
  expect(await section().findByRole("textbox")).toHaveValue("rack 4\nB");
});

it.each([200, 409])("does not bring back text after a later discard when a save is answered with %s", async (status) => {
  const { user, answer } = await reopenWhileSaving("A");
  await refuse(user, "B");
  await user.click(screen.getByRole("button", { name: "Reopen host" }));
  await screen.findByTestId("notes-section");
  await user.click(await section().findByRole("button", { name: "Cancel" }));
  const claims = screen.queryAllByText(/Your text is kept/).length; // of B
  await answer(status);

  expect(unsavedNotes(HOST_ID)).toBeUndefined();
  expect(screen.queryAllByText(/Your text is kept/)).toHaveLength(claims);
});

it("keeps a text refused after the panel was reopened and only looked at", async () => {
  const { user, answer } = await reopenWhileSaving("A");
  await user.click(section().getByRole("button", { name: "Edit" }));
  await user.keyboard("{Escape}");
  await answer(409);

  expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nA");
  expect(screen.getByText(/Your text is kept/)).toBeInTheDocument();
});

it.each(["before", "after"])("keeps a refused text %s a later one is saved", async (when) => {
  const { user, answer } = await reopenWhileSaving("A");
  if (when === "before") await answer(409);
  await user.click(section().getByRole("button", { name: "Edit" }));
  await user.type(section().getByRole("textbox"), "B");
  await close(user);
  await waitFor(() => expect(stored).toBe("rack 4\nB"));
  if (when === "after") await answer(409);

  expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nA");
});

it("keeps a later refused text when an earlier save of the same draft succeeds", async () => {
  const user = await editWhileChanged("A", "edited");
  await close(user);
  await waitFor(() => expect(unsavedNotes(HOST_ID)).toBeDefined());
  const reopenAndType = async (typed: string) => {
    await user.click(screen.getByRole("button", { name: "Reopen host" }));
    await screen.findByTestId("notes-section");
    await user.type(await section().findByRole("textbox"), typed);
  };
  await reopenAndType("1");
  const answer = holdSave();
  await user.click(section().getByRole("button", { name: "Save" }));
  await close(user);
  await reopenAndType("2");
  put.mockImplementationOnce(async () => ({
    error: { message: "refused" }, response: new Response(null, { status: 500 }),
  }));
  await user.click(section().getByRole("button", { name: "Save" }));
  await close(user);
  await waitFor(() => expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nA2"));

  await answer(200);
  expect(unsavedNotes(HOST_ID)?.text).toBe("rack 4\nA2");
});
