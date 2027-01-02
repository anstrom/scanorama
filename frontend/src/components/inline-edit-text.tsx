import { useState, useRef } from "react";
import { Pencil, Check, X } from "lucide-react";
import { isConflict } from "../api/errors";
import { LengthError } from "./length-error";
import { cn, overLimit } from "../lib/utils";

/** Text that was not saved, to carry on editing with after the editor is gone. */
export interface InlineEditDraft {
  text: string;
  /** The value editing started from. */
  startValue: string;
  /** Why saving failed; null when the value had changed. */
  error: string | null;
  /** The value had changed since editing started. */
  conflict: boolean;
}

export interface InlineEditTextProps {
  value: string;
  /** Shown instead of value while not editing, "" for the placeholder; the editor still starts from value. */
  displayValue?: string;
  /** Names the field edited, for when what is shown is not the value itself. */
  editLabel?: string;
  /** Tooltip on the shown value. */
  title?: string;
  placeholder?: string;
  multiline?: boolean;
  /** Standalone editor opened by a separate trigger. Keep drafts until Save or Cancel. */
  onClose?: () => void;
  /** Show an error without cutting pasted text. */
  maxCharacters?: number;
  /**
   * Saves newValue. seenValue is the value the user knows to be replacing: the
   * one editing started from or, after a conflict, the current one shown.
   * Reject with a 409 ApiError when the stored value is another by now.
   */
  onSave: (newValue: string, seenValue: string) => Promise<void>;
  /** Opens the editor with this text; read on mount only. */
  initialDraft?: InlineEditDraft;
  /** Gets the text left unsaved after a failure, and null when the user discards a change. */
  onDraftChange?: (draft: InlineEditDraft | null) => void;
  disabled?: boolean;
  className?: string;
}

/**
 * InlineEditText renders a display value that can be clicked to enter an
 * inline edit mode. Pressing Enter (or Ctrl+Enter in multiline mode) saves;
 * Escape cancels. Leaving the editor (the field and its buttons) saves changed
 * multiline text and cancels a single-line edit. A standalone editor stays
 * open on blur. Switching to another window does neither. On save error the component stays in edit mode and reports the
 * error via a small message below the input. When the value changed meanwhile
 * (a 409), the current one is shown next to the user's text, and only an
 * explicit save replaces it: leaving the editor does not.
 */
export function InlineEditText({
  value,
  displayValue,
  editLabel,
  title,
  placeholder = "—",
  multiline = false,
  onClose,
  maxCharacters,
  onSave,
  initialDraft,
  onDraftChange,
  disabled = false,
  className,
}: InlineEditTextProps) {
  const [isEditing, setIsEditing] = useState(!!initialDraft || !!onClose);
  const [inputValue, setInputValue] = useState(initialDraft?.text ?? value);
  // What editing started from: value itself can change meanwhile.
  const [startValue, setStartValue] = useState(initialDraft?.startValue ?? value);
  const [isSaving, setIsSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(initialDraft?.error ?? null);
  const [hasConflict, setHasConflict] = useState(initialDraft?.conflict ?? false);
  // A restored draft must not take the focus from where the user is.
  const [focusEditor, setFocusEditor] = useState(!initialDraft);

  const tooLong = maxCharacters != null && overLimit(inputValue, maxCharacters);
  const inputRef = useRef<HTMLInputElement | HTMLTextAreaElement>(null);

  // Set when the user cancels while a save runs: its failure leaves no draft.
  const cancelledRef = useRef(false);

  function startEditing() {
    if (disabled) return;
    setInputValue(value);
    setStartValue(value);
    setSaveError(null);
    setHasConflict(false);
    setFocusEditor(true);
    setIsEditing(true);
  }

  function cancelEditing() {
    cancelledRef.current = true;
    setIsEditing(false);
    setInputValue(value);
    setSaveError(null);
    setHasConflict(false);
    if (hasConflict || saveError || inputValue.trim() !== startValue.trim()) onDraftChange?.(null);
    onClose?.();
  }

  async function commitSave() {
    if (isSaving || tooLong) return;
    const trimmed = inputValue.trim();
    cancelledRef.current = false;
    setSaveError(null);
    setIsSaving(true);
    try {
      await onSave(trimmed, hasConflict ? value : startValue);
      setIsEditing(false);
      setHasConflict(false);
      if (!cancelledRef.current) onClose?.();
    } catch (err) {
      const conflict = isConflict(err);
      const error = conflict ? null : err instanceof Error ? err.message : "Save failed.";
      setSaveError(error);
      setHasConflict(hasConflict || conflict);
      if (cancelledRef.current) return;
      onDraftChange?.({ text: inputValue, startValue, error, conflict: hasConflict || conflict });
    } finally {
      setIsSaving(false);
    }
  }

  function handleBlur(e: React.FocusEvent) {
    const editor = e.currentTarget;
    // Focus moves between the field and its buttons; and it stays where it was
    // when only the window lost focus.
    if (editor.contains(e.relatedTarget) || editor.contains(document.activeElement)) return;
    if (isSaving || onClose) return;
    if (hasConflict) {
      onDraftChange?.({ text: inputValue, startValue, error: saveError, conflict: true });
      return;
    }
    // Saving trims the text, so compare it that way.
    if (multiline && inputValue.trim() !== startValue.trim()) {
      void commitSave();
    } else if (!saveError) {
      setIsEditing(false);
    }
  }

  // On the whole editor, so that Escape also cancels from the buttons instead
  // of reaching a surrounding dialog, which would close.
  function handleEscape(e: React.KeyboardEvent) {
    if (e.key === "Escape") {
      e.preventDefault();
      cancelEditing();
    }
  }

  function handleKeyDown(e: React.KeyboardEvent) {
    if (!multiline && e.key === "Enter") {
      e.preventDefault();
      void commitSave();
      return;
    }
    if (multiline && e.key === "Enter" && e.ctrlKey) {
      e.preventDefault();
      void commitSave();
    }
  }

  const sharedInputClass =
    "flex-1 px-2 py-0.5 text-xs rounded border border-border bg-surface text-text-primary focus:outline-none focus:ring-1 focus:ring-border min-w-0";

  if (isEditing) {
    return (
      <div
        className={cn("space-y-1", className)}
        data-unsaved-draft={hasConflict || inputValue.trim() !== startValue.trim() || undefined}
        onBlur={handleBlur}
        onKeyDown={handleEscape}
      >
        <div className="flex items-start gap-1.5">
          {multiline ? (
            <textarea
              ref={inputRef as React.RefObject<HTMLTextAreaElement>}
              value={inputValue}
              onChange={(e) => setInputValue(e.target.value)}
              onKeyDown={handleKeyDown}
              readOnly={isSaving}
              autoFocus={focusEditor}
              aria-label="Edit notes"
              rows={3}
              className={cn(sharedInputClass, "resize-y")}
            />
          ) : (
            <input
              ref={inputRef as React.RefObject<HTMLInputElement>}
              type="text"
              value={inputValue}
              onChange={(e) => setInputValue(e.target.value)}
              onKeyDown={handleKeyDown}
              readOnly={isSaving}
              autoFocus={focusEditor}
              aria-label={editLabel ?? "Edit value"}
              className={sharedInputClass}
            />
          )}
          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => void commitSave()}
            disabled={tooLong}
            aria-disabled={isSaving || tooLong}
            aria-label="Save"
            className="p-0.5 rounded text-success hover:bg-surface-raised shrink-0"
          >
            <Check className="h-3 w-3" />
          </button>
          <button
            type="button"
            onMouseDown={(e) => e.preventDefault()}
            onClick={cancelEditing}
            aria-label="Cancel"
            className="p-0.5 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised shrink-0"
          >
            <X className="h-3 w-3" />
          </button>
        </div>
        {hasConflict && (
          <div className="space-y-1 text-[11px]">
            <p role="alert" className="text-danger">
              {value === startValue
                ? "Not saved: this changed since you started editing, and the current text could not be loaded."
                : "Not saved: this changed since you started editing. Save replaces the current text with yours, Cancel keeps it."}
            </p>
            {value !== startValue && (
              <div role="group" aria-label="Current text">
                <p className="text-text-muted">Current text</p>
                <p className="max-h-40 overflow-y-auto whitespace-pre-wrap break-words rounded border border-border px-2 py-0.5 text-xs text-text-secondary">
                  {value || <span className="italic text-text-muted">Empty</span>}
                </p>
              </div>
            )}
          </div>
        )}
        {maxCharacters != null && <LengthError label={editLabel ?? "Text"} value={inputValue} max={maxCharacters} />}
        {saveError && (
          <p className="text-[11px] text-danger">{saveError}</p>
        )}
        {editLabel && (
          <p aria-hidden="true" className="text-[11px] text-text-muted">{editLabel}</p>
        )}
        {multiline && (
          <p className="text-[11px] text-text-muted">
            {hasConflict ? "Ctrl+Enter saves" : "Ctrl+Enter or leaving the field saves"} · Esc cancels
          </p>
        )}
      </div>
    );
  }

  const shown = displayValue ?? value;
  const isEmpty = !shown;
  return (
    <div className={cn("flex items-center gap-1.5 group min-w-0", className)}>
      <button
        type="button"
        onClick={startEditing}
        disabled={disabled}
        aria-label="Edit"
        title={title}
        className={cn(
          "text-left min-w-0 flex-1",
          multiline ? "whitespace-pre-wrap break-words" : "break-all",
          "text-xs",
          isEmpty
            ? "text-text-muted italic"
            : "text-text-secondary",
          !disabled && "hover:text-text-primary cursor-text",
          disabled && "cursor-default",
        )}
      >
        {isEmpty ? placeholder : shown}
      </button>
      {!disabled && (
        <button
          type="button"
          onClick={startEditing}
          aria-hidden="true"
          tabIndex={-1}
          className="p-0.5 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised shrink-0 opacity-0 group-hover:opacity-100 transition-opacity"
        >
          <Pencil className="h-2.5 w-2.5" />
        </button>
      )}
    </div>
  );
}
