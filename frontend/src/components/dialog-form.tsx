import type { ComponentProps, ReactNode } from "react";

/**
 * The form of a dialog: its fields scroll when the window is too low for them,
 * while the error and the buttons stay in view. The dialog around it is a flex
 * column with a maximum height.
 */
export function DialogForm({ error, buttons, children, ...form }: {
  error?: string | null;
  buttons: ReactNode;
} & Omit<ComponentProps<"form">, "className">) {
  return (
    <form {...form} className="flex min-h-0 flex-col">
      <div className="min-h-0 space-y-5 overflow-y-auto overscroll-contain px-5 py-4">{children}</div>
      <div className="shrink-0 space-y-3 border-t border-border px-5 py-3">
        {error && <p role="alert" className="text-xs text-danger wrap-anywhere">{error}</p>}
        <div className="flex justify-end gap-2">{buttons}</div>
      </div>
    </form>
  );
}
