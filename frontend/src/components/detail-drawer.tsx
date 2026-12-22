import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { cn } from "../lib/utils";

/**
 * Right-hand detail drawer with its backdrop. Escape and a backdrop click
 * close it, and focus moves into it while it is open.
 */
export function DetailDrawer({
  label,
  onClose,
  children,
}: {
  label: string;
  onClose: () => void;
  children: React.ReactNode;
}) {
  const dismissProps = useDialogDismiss(onClose);

  return (
    <>
      <div
        className="fixed inset-0 bg-black/40 z-40"
        onClick={onClose}
        aria-hidden="true"
      />
      <div
        role="dialog"
        {...dismissProps}
        aria-modal="true"
        aria-label={label}
        className={cn(
          "fixed top-0 right-0 bottom-0 z-50",
          "w-full max-w-110",
          "bg-surface border-l border-border",
          "flex flex-col overflow-hidden shadow-xl",
        )}
      >
        {children}
      </div>
    </>
  );
}
