interface ViewSwitchProps {
  coverage: boolean;
  onChange: (coverage: boolean) => void;
}

const VIEWS = [
  { label: "List", coverage: false, title: undefined },
  { label: "Coverage", coverage: true, title: "Show what is known and missing for each host" },
];

/** Switches the page between the host list and the coverage table. */
export function ViewSwitch({ coverage, onChange }: ViewSwitchProps) {
  return (
    <div role="group" aria-label="View" className="flex shrink-0 rounded border border-border text-xs">
      {VIEWS.map((view) => (
        <button
          key={view.label}
          type="button"
          title={view.title}
          aria-pressed={view.coverage === coverage}
          onClick={() => { if (view.coverage !== coverage) onChange(view.coverage); }}
          className="h-6.5 rounded-sm px-3 text-text-secondary hover:text-text-primary aria-pressed:bg-accent/15 aria-pressed:font-medium aria-pressed:text-accent focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent"
        >
          {view.label}
        </button>
      ))}
    </div>
  );
}
