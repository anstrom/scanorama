import type { InlineEditDraft } from "../../components/inline-edit-text";
import { authGeneration, subscribe } from "../../lib/auth";

// Notes that were not saved, by host ID. Closing the panel saves them and
// unmounts the editor before the answer, so a refused text is kept here until
// the panel is opened again.
//
// Drafts belong to the sign-in they were typed in: whoever signs in next must
// not see or save them. A sign-in or sign-out drops them all, and an answer to
// a save from before it changes nothing.
//
// The panel can be closed and opened again before a save is answered, so
// answers can arrive out of order. Saves and discards are numbered: a failed
// save does not replace the text of a later one, nor bring back what was
// discarded after it began, and a finished one drops only its own editor's text.
interface UnsavedNotes {
  draft: InlineEditDraft;
  /** The number of the save, or of the editor, the text is from. */
  order: number;
  /** The editor the text was typed in, and those opened with it since. */
  origin: number;
}

const unsaved = new Map<string, UnsavedNotes>();
/** The number of the last discard, by host ID. */
const discarded = new Map<string, number>();
let lastOrder = 0;
let generation = authGeneration();

function clear(): void {
  unsaved.clear();
  discarded.clear();
}

function dropAfterAuthChange(): void {
  if (generation === authGeneration()) return;
  generation = authGeneration();
  clear();
}
subscribe(dropAfterAuthChange);

/** The host's unsaved notes from the current sign-in, if any. */
export function unsavedNotes(hostId: string): InlineEditDraft | undefined {
  dropAfterAuthChange();
  return unsaved.get(hostId)?.draft;
}

/** One mounted editor of a host's notes, in the sign-in it was opened in. */
export interface NotesEdit {
  /** The unsaved text the editor opens with. */
  initialDraft: InlineEditDraft | undefined;
  /** Whether the sign-in is still the one the editor was opened in. */
  isCurrent: () => boolean;
  /** A save begins. An editor runs one at a time. */
  saving: () => void;
  /** That save succeeded. */
  saved: () => void;
  /** Whether keep would keep the text of that save. */
  canKeep: () => boolean;
  /** Keeps text that is not saved, unless there is later text or a later discard. */
  keep: (draft: InlineEditDraft) => void;
  /** The user discarded the text. */
  discard: () => void;
}

export function openNotesEdit(hostId: string): NotesEdit {
  dropAfterAuthChange();
  const openedIn = generation;
  const restored = unsaved.get(hostId);
  let order = ++lastOrder;
  const origin = restored?.origin ?? order;

  const isCurrent = () => openedIn === authGeneration();
  const canKeep = () =>
    isCurrent() &&
    order > (discarded.get(hostId) ?? 0) &&
    order >= (unsaved.get(hostId)?.order ?? 0);

  return {
    initialDraft: restored?.draft,
    isCurrent,
    saving: () => {
      order = ++lastOrder;
    },
    saved: () => {
      const kept = unsaved.get(hostId);
      if (isCurrent() && kept?.origin === origin && kept.order <= order) unsaved.delete(hostId);
    },
    canKeep,
    keep: (draft) => {
      if (canKeep()) unsaved.set(hostId, { draft, order, origin });
    },
    discard: () => {
      if (!isCurrent()) return;
      discarded.set(hostId, ++lastOrder);
      unsaved.delete(hostId);
    },
  };
}

/** Test helper: forgets every draft. */
export const clearUnsavedNotesForTests = clear;
