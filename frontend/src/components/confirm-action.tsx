import { Button } from "./button";

/** Replaces a destructive action in its row or drawer until the user decides. */
export function ConfirmAction({
  question,
  pending,
  onCancel,
  onConfirm,
}: {
  question: string;
  pending: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  return (
    <div
      role="group"
      aria-label={question}
      className="flex flex-wrap items-center justify-end gap-2 text-xs"
      onKeyDown={(event) => {
        if (event.key !== "Escape" || pending) return;
        event.stopPropagation();
        onCancel();
      }}
    >
      <span className="max-w-52 text-left whitespace-normal wrap-anywhere text-text-secondary">
        {question}
      </span>
      <div className="flex gap-1">
        <Button type="button" autoFocus variant="secondary" disabled={pending} onClick={onCancel}>
          Cancel
        </Button>
        <Button type="button" variant="danger" loading={pending} onClick={onConfirm}>
          Confirm
        </Button>
      </div>
    </div>
  );
}
