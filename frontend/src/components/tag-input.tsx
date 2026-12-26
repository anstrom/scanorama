import { useState, useRef, useCallback, useEffect, useId } from "react";
import { X } from "lucide-react";
import { getErrorMessage } from "../api/errors";
import { cn } from "../lib/utils";

const automaticTag = "slow-scan";
const automaticTagHint = "Scanorama assigns slow-scan automatically from scan times.";

const savingHint = "Still saving the last change. Try again in a moment.";

interface TagError {
  message: string;
  /** The message is about the text in the input, so editing the text clears it. */
  aboutInput: boolean;
}

interface TagInputProps {
  tags: string[];
  allTags?: string[];
  /**
   * Saves the new list. When the returned promise rejects, the reason is shown
   * and a tag that was being added goes back in the input.
   */
  onChange: (tags: string[]) => void | Promise<void>;
  /**
   * Whether a change is being saved, also one started before this input was
   * mounted. Until it is done no other change is made: it would be based on a
   * list that may be refused.
   */
  saving?: boolean;
  disabled?: boolean;
  placeholder?: string;
}

/** Why the input refuses a normalized tag, or null when it may be added. */
function refusalReason(tag: string, tags: string[]): string | null {
  if (tag === "") return "A tag cannot be empty.";
  if (tag === automaticTag) return automaticTagHint;
  if (tags.includes(tag)) return `"${tag}" is already added.`;
  return null;
}

export function TagInput({
  tags,
  allTags = [],
  onChange,
  saving = false,
  disabled = false,
  placeholder = "Add tag…",
}: TagInputProps) {
  const [input, setInput] = useState("");
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(-1);
  const [error, setError] = useState<TagError | null>(null);
  const errorId = useId();
  // Covers the moment until the parent renders with `saving`.
  const saveStarted = useRef(false);
  // The hint has served its purpose once the change is saved.
  const shownError = error?.message === savingHint && !saving ? null : error;
  const inputRef = useRef<HTMLInputElement>(null);
  const containerRef = useRef<HTMLDivElement>(null);

  const candidate = input.trim().toLowerCase();
  const canCreate = candidate !== "" && candidate !== automaticTag && !tags.includes(candidate);
  const suggestions = allTags.filter(
    (t) =>
      t.toLowerCase() !== automaticTag &&
      t.toLowerCase().includes(input.toLowerCase()) &&
      !tags.includes(t),
  );

  // All selectable items in the dropdown: "create" option first, then suggestions.
  const dropdownItems: string[] = [
    ...(canCreate ? [candidate] : []),
    ...suggestions,
  ];

  const save = useCallback(
    async (next: string[], failure: string, added?: string) => {
      saveStarted.current = true;
      try {
        await onChange(next);
      } catch (err) {
        // Text typed since then is newer than the refused tag and stays.
        const restore = added !== undefined && !inputRef.current?.value;
        if (restore) setInput(added);
        setError({ message: `${failure}: ${getErrorMessage(err)}`, aboutInput: restore });
      } finally {
        saveStarted.current = false;
      }
    },
    [onChange],
  );

  const addTag = useCallback(
    (tag: string) => {
      const trimmed = tag.trim().toLowerCase();
      const refusal =
        refusalReason(trimmed, tags) ?? (saving || saveStarted.current ? savingHint : null);
      setError(refusal ? { message: refusal, aboutInput: true } : null);
      if (refusal) return;
      setInput("");
      setOpen(false);
      setActiveIndex(-1);
      void save([...tags, trimmed], `Could not add "${trimmed}"`, trimmed);
    },
    [tags, save, saving],
  );

  const removeTag = useCallback(
    (tag: string) => {
      const busy = saving || saveStarted.current;
      setError(busy ? { message: savingHint, aboutInput: false } : null);
      if (busy) return;
      void save(tags.filter((t) => t !== tag), `Could not remove "${tag}"`);
    },
    [tags, save, saving],
  );

  function handleKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (!open) setOpen(true);
      setActiveIndex((i) => Math.min(i + 1, dropdownItems.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActiveIndex((i) => Math.max(i - 1, -1));
    } else if (e.key === "Enter" || e.key === ",") {
      e.preventDefault();
      if (activeIndex >= 0 && dropdownItems[activeIndex]) {
        addTag(dropdownItems[activeIndex]!);
      } else if (input !== "") {
        addTag(input);
      }
    } else if (e.key === "Backspace" && input === "" && tags.length > 0) {
      removeTag(tags[tags.length - 1]!);
    } else if (e.key === "Escape") {
      // Escape closes the suggestions, then discards the draft, and only then
      // reaches the drawer or dialog around the input.
      if (open && dropdownItems.length > 0) {
        e.preventDefault();
      } else if (input !== "") {
        e.preventDefault();
        setInput("");
        setError(null);
      }
      setOpen(false);
      setActiveIndex(-1);
    }
  }

  // Close dropdown on outside click
  useEffect(() => {
    function handler(e: MouseEvent) {
      if (
        containerRef.current &&
        !containerRef.current.contains(e.target as Node)
      ) {
        setOpen(false);
      }
    }
    document.addEventListener("mousedown", handler);
    return () => document.removeEventListener("mousedown", handler);
  }, []);

  return (
    <div ref={containerRef} className="relative">
      <div
        className={cn(
          "flex flex-wrap gap-1 p-1.5 rounded border border-border bg-surface",
          "min-h-7 cursor-text",
          disabled && "opacity-60 pointer-events-none",
        )}
        onClick={() => inputRef.current?.focus()}
      >
        {tags.map((tag) => (
          <span
            key={tag}
            className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-full text-[11px] font-medium bg-accent/15 text-accent border border-accent/20"
          >
            {tag}
            {!disabled && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  removeTag(tag);
                }}
                aria-label={`Remove tag "${tag}"`}
                className="ml-0.5 rounded-full hover:bg-accent/20 transition-colors"
              >
                <X className="h-2.5 w-2.5" />
              </button>
            )}
          </span>
        ))}

        {!disabled && (
          <input
            ref={inputRef}
            type="text"
            value={input}
            onChange={(e) => {
              setInput(e.target.value);
              setError((current) => (current?.aboutInput ? null : current));
              setOpen(true);
              setActiveIndex(-1);
            }}
            onFocus={() => setOpen(true)}
            onKeyDown={handleKeyDown}
            placeholder={tags.length === 0 ? placeholder : ""}
            aria-invalid={shownError?.aboutInput ?? false}
            aria-describedby={shownError?.aboutInput ? errorId : undefined}
            className="flex-1 min-w-16 bg-transparent text-xs text-text-primary placeholder:text-text-muted outline-none px-0.5"
          />
        )}
      </div>

      {shownError ? (
        <p id={errorId} role="alert" className="mt-1 text-xs text-danger break-words">
          {shownError.message}
        </p>
      ) : open && candidate === automaticTag ? (
        <p role="status" className="mt-1 text-xs text-text-muted">
          {automaticTagHint}
        </p>
      ) : null}
      {open && dropdownItems.length > 0 && (
        <div
          role="listbox"
          className="absolute left-0 top-full mt-1 z-30 w-full bg-surface border border-border rounded-md shadow-lg py-1 max-h-40 overflow-y-auto"
        >
          {dropdownItems.map((item, idx) => {
            const isCreate = idx === 0 && canCreate;
            const isActive = idx === activeIndex;
            return (
              <button
                key={`${isCreate ? "create" : "suggest"}-${item}`}
                type="button"
                role="option"
                aria-selected={isActive}
                onMouseDown={(e) => {
                  e.preventDefault();
                  addTag(item);
                }}
                onMouseEnter={() => setActiveIndex(idx)}
                className={cn(
                  "w-full text-left px-3 py-1.5 text-xs",
                  isActive ? "bg-surface-raised" : "hover:bg-surface-raised",
                  isCreate ? "flex items-center gap-1.5" : "text-text-primary",
                )}
              >
                {isCreate ? (
                  <>
                    <span className="text-text-muted">Create</span>
                    <span className="font-medium text-accent">"{item}"</span>
                  </>
                ) : (
                  item
                )}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
