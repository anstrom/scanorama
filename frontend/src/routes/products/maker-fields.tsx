import { useEffect, useId, useMemo, useState, type ComponentProps, type ReactNode } from "react";
import type { EvidencerulesProductEntry } from "../../api/generated";
import { Button } from "../../components";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import {
  buildPattern, bundledFamily, describePattern, knownNames, makerProblems, parseModels,
  type MakerDraft, type MakerField, type Problem,
} from "./maker-draft";

/** A preview that didn't start, and why. */
export interface Attempt { draft: MakerDraft; problem: Problem; fromServer?: boolean }

const TYPING_PAUSE_MS = 500;
const PROBLEMS_SHOWN = 5;

/** The value once typing pauses, or at once when a preview was tried. */
function useSettled<T>(value: T, attempt?: Attempt) {
  const [settled, setSettled] = useState(value);
  const [tried, setTried] = useState(attempt);
  if (attempt !== tried) {
    setTried(attempt);
    setSettled(value);
  }
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), TYPING_PAUSE_MS);
    return () => clearTimeout(timer);
  }, [value]);
  return settled;
}

function selectLine(list: HTMLTextAreaElement, line: number) {
  const lines = list.value.split("\n");
  const start = lines.slice(0, line - 1).reduce((sum, text) => sum + text.length + 1, 0);
  list.setSelectionRange(start, start + lines[line - 1].length);
  list.scrollTop = (list.scrollHeight / lines.length) * (line - 2);
}

function Problems({ id, items }: { id: string; items: Problem[] }) {
  if (!items.length) return null;
  const hidden = items.length - PROBLEMS_SHOWN;
  return (
    <div id={id} role="alert" className="text-danger">
      {items.slice(0, PROBLEMS_SHOWN).map((p, i) => (
        <p key={i}>{p.line && <><span className="font-medium">Line {p.line}:</span> </>}{p.message}</p>
      ))}
      {hidden > 0 && <p>{hidden} more {hidden === 1 ? "line has" : "lines have"} a problem.</p>}
    </div>
  );
}

function Models({ text, problems }: { text: string; problems: Problem[] }) {
  const { rows } = useMemo(() => parseModels(text), [text]);
  const wrong = new Set(problems.map((p) => p.line));
  if (!rows.length) return null;
  return (
    <div className="space-y-1">
      <p>Scanorama reads {rows.length === 1 ? "1 line" : `${rows.length} lines`} like this:</p>
      <div role="region" aria-label="Codes and models as read" tabIndex={0}
        className="relative max-h-40 overflow-auto rounded border border-border">
        <table className="w-full text-left">
          <thead className="sticky top-0 bg-surface-raised">
            <tr>
              {["Line", "Code", "Model"].map((name) => (
                <th key={name} className="whitespace-nowrap px-2 py-1 font-medium">{name}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map(({ line, code, model }) => (
              <tr key={line} className={cn("border-t border-border/50", wrong.has(line) && "bg-danger/10 text-danger")}>
                <td className="whitespace-nowrap px-2 py-1 tabular-nums">{line}</td>
                <td className="whitespace-nowrap px-2 py-1 font-mono">{code || "—"}</td>
                <td className="w-full px-2 py-1">{model || "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function MakerFields({ draft, setDraft, products, ownId, attempt }: {
  draft: MakerDraft;
  setDraft: (draft: MakerDraft) => void;
  products: EvidencerulesProductEntry[];
  ownId?: string;
  attempt?: Attempt;
}) {
  const id = useId();
  const [edited, setEdited] = useState<ReadonlySet<MakerField>>(new Set());
  const [detailsOpen] = useState(!!(draft.source || draft.license));
  const settled = useSettled(useMemo(() => ({ draft, edited }), [draft, edited]), attempt);
  const found = useMemo(() => makerProblems(settled.draft, products, ownId), [settled, products, ownId]);
  const names = useMemo(() => knownNames(products, draft.maker), [products, draft.maker]);
  const known = bundledFamily(draft, products);

  useEffect(() => {
    if (!attempt) return;
    const { field, line } = attempt.problem;
    const control = document.getElementById(`${id}-${field}`);
    control?.closest("details")?.setAttribute("open", "");
    control?.focus();
    if (line && control instanceof HTMLTextAreaElement) selectLine(control, line);
  }, [attempt, id]);

  function problemsOf(field: MakerField) {
    const own = found.filter((p) => p.field === field && (attempt || settled.edited.has(field)));
    // The server's answer stays until the text that it is about changes.
    const server = attempt?.fromServer && attempt.problem.field === field &&
      attempt.draft[field] === draft[field] && attempt.draft.pattern === draft.pattern;
    return server ? [attempt.problem, ...own] : own;
  }

  function change(field: MakerField, value: string) {
    setEdited((prev) => new Set(prev).add(field));
    setDraft({ ...draft, [field]: value });
  }

  function control(field: MakerField, hint?: ReactNode) {
    const invalid = problemsOf(field).length > 0;
    return {
      id: `${id}-${field}`, value: draft[field] ?? "", "aria-invalid": invalid || undefined,
      "aria-describedby": [hint && `${id}-${field}-hint`, invalid && `${id}-${field}-problem`]
        .filter(Boolean).join(" ") || undefined,
    };
  }

  function frame(field: MakerField, label: string, input: ReactNode, hint?: ReactNode) {
    return (
      <div className="min-w-0 space-y-1">
        <label htmlFor={`${id}-${field}`} className="block font-medium">{label}</label>
        {input}
        <Problems id={`${id}-${field}-problem`} items={problemsOf(field)} />
        {hint && <p id={`${id}-${field}-hint`} className="text-text-secondary">{hint}</p>}
      </div>
    );
  }

  const text = (field: MakerField, label: string, hint?: ReactNode, props?: ComponentProps<"input">) => frame(field, label, (
    <input {...props} {...control(field, hint)} spellCheck={false}
      className={cn(controlStyles.field, "block w-full", props?.className)}
      onChange={(e) => change(field, e.target.value)} />
  ), hint);

  const network = draft.input === "network_name";
  const simple = draft.pattern === undefined;
  const matches = describePattern(draft);
  const pair = "grid gap-3 sm:grid-cols-2";
  return (
    <>
      <p>Scanorama only suggests these products. What you choose for a host takes priority.</p>
      <div className={pair}>
        {text("maker", "Maker", undefined, { list: `${id}-makers`, placeholder: "Aster Works" })}
        {text("family", "Product family", known
          ? "Scanorama already knows this family. Your models are added to it."
          : "A name for the whole range. Hosts with a code that isn't in your list show this name.",
        { list: `${id}-families`, placeholder: "Aster readers" })}
      </div>
      <datalist id={`${id}-makers`}>{names.makers.map((name) => <option key={name} value={name} />)}</datalist>
      <datalist id={`${id}-families`}>{names.families.map((name) => <option key={name} value={name} />)}</datalist>

      <fieldset className="space-y-1">
        <legend className="mb-1 font-medium">Where is the model code?</legend>
        {([
          ["network_name", "In the device's network name"],
          ["mdns.device", "In the model that the device reports over mDNS"],
        ] as const).map(([value, label]) => (
          <label key={value} className="flex items-center gap-2 py-0.5">
            <input type="radio" name={`${id}-input`} className="accent-accent" checked={draft.input === value}
              onChange={() => setDraft({ ...draft, input: value })} />
            {label}
          </label>
        ))}
      </fieldset>

      <div className="space-y-2">
        {simple ? (
          <div className={pair}>
            {text("example", network ? "Example network name" : "Example of a reported model", undefined,
              { placeholder: "aster-r2b", className: "font-mono", autoCapitalize: "none" })}
            {text("code", "Code in the example", undefined,
              { placeholder: "r2b", className: "font-mono", autoCapitalize: "none" })}
          </div>
        ) : text("pattern", "Pattern",
          "A regular expression. Start it with ^, end it with $ and mark the code with (?P<code>…).",
          { placeholder: "^aster-(?P<code>[a-z0-9]+)$", className: "font-mono", autoCapitalize: "none" })}
        {simple && matches && <p role="status">{matches}</p>}
        <Button variant="secondary" type="button" onClick={() => setDraft({
          ...draft, pattern: simple ? buildPattern(draft.example, draft.code) ?? "" : undefined,
        })}>{simple ? "Edit pattern" : "Use an example instead"}</Button>
      </div>

      {text("adapter", "Network adapter maker (optional)",
        "Set this when other makers could use similar names. Then a host matches only if its network adapter is from this maker.",
        { list: `${id}-makers`, placeholder: "Aster Works" })}

      {frame("list", "Codes and models", (
        <textarea {...control("list", true)} spellCheck={false} autoCapitalize="none"
          placeholder={"r1; Aster R1\nr2; Aster R2\nr2b; Aster R2"}
          className={cn(controlStyles.field, "block h-32 w-full p-2 font-mono")}
          onChange={(e) => change("list", e.target.value)} />
      ), "One code and its model on each line. Paste two columns from a spreadsheet, or put a semicolon between them.")}
      <Models text={draft.list} problems={problemsOf("list")} />

      <details open={detailsOpen}>
        <summary className="cursor-pointer text-accent">More details</summary>
        <div className="mt-2 space-y-3">
          {text("source", "Web address of the list (optional)", undefined,
            { inputMode: "url", placeholder: "https://example.com/models" })}
          {text("license", "License of the list (optional)")}
        </div>
      </details>
    </>
  );
}
