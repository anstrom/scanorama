import type {
  EvidencerulesLocalModelTable, EvidencerulesProductEntry, EvidencerulesRuleValidation,
} from "../../api/generated";
import { overLimit } from "../../lib/utils";

/** The button and the dialog that it opens have the same name. */
export const addMakerLabel = (saveNotice?: string) => saveNotice ? "Preview a new maker" : "Add a maker";

/** What the form holds, as the user typed it. */
export interface MakerDraft {
  maker: string;
  family: string;
  input: EvidencerulesLocalModelTable["input"];
  example: string;
  code: string;
  /** Set when the user writes the pattern instead of giving an example. */
  pattern?: string;
  adapter: string;
  list: string;
  source: string;
  license: string;
}

export type MakerField = Exclude<keyof MakerDraft, "input">;
export interface Problem { field: MakerField; line?: number; message: string }

const MAX_ROWS = 500;
const MAX_NAME = 120;
const MAX_CODE_BYTES = 64;
const MAX_PATTERN_BYTES = 256;
const MAX_ID_BYTES = 96;
const MAX_SOURCE_BYTES = 2048;

const bytes = (text: string) => new TextEncoder().encode(text).length;
const fold = (text = "") => text.trim().toLowerCase();

// ── Codes and models ────────────────────────────────────────────────────────

export interface ModelRow { line: number; code: string; model: string }

// An Apple code such as Mac14,2 contains a comma, so a comma followed by digits
// and a space belongs to the code.
const codeWithComma = /^[^\s,]*\d,\d+\s/;

function listSeparator(lines: string[]) {
  if (lines.some((line) => line.includes("\t"))) return "\t";
  if (lines.some((line) => line.includes(";"))) return ";";
  const commasInCodes = lines.every((line) => !/^[^\s,]*,/.test(line) || codeWithComma.test(line));
  return commasInCodes ? /\s+/ : /\s*,\s*|\s+/;
}

/** Reads one code and model per line. The whole list has one kind of separator. */
export function parseModels(text: string) {
  const lines = text.split(/\r\n|\r|\n/)
    .map((content, i) => ({ line: i + 1, content: content.trimEnd() }))
    .filter(({ content }) => content.trim());
  const columns = typeof listSeparator(lines.map((l) => l.content)) === "string";
  const separator = listSeparator(lines.map((l) => columns ? l.content : l.content.trim()));
  const rows = lines.map(({ line, content }): ModelRow => {
    const row = columns ? content : content.trim();
    const at = row.search(separator);
    if (at < 0) return { line, code: row.trim(), model: "" };
    const length = typeof separator === "string" ? separator.length : row.slice(at).match(separator)![0].length;
    return { line, code: row.slice(0, at).trim(), model: row.slice(at + length).trim() };
  });
  return { rows, separator };
}

/** The list as text that parseModels reads back. Semicolons are easier to type than tabs. */
function modelText(rows: EvidencerulesLocalModelTable["rows"]) {
  const separator = rows.some((r) => `${r.code}${r.model}`.includes(";")) ? "\t" : "; ";
  return rows.map((r) => `${r.code}${separator}${r.model}`).join("\n");
}

// ── Pattern ─────────────────────────────────────────────────────────────────

const punctuation = { ",": "comma", _: "underscore", "-": "hyphen" };
const marks = Object.keys(punctuation) as (keyof typeof punctuation)[];
const codeShape = /^[a-z0-9][a-z0-9,_-]*$/i;
const codeRules = "Start the code with a letter or digit. After that, it can also have commas, hyphens and underscores.";
const escapeText = (text: string) => text.replace(/[\\.+*?()|[\]{}^$]/g, "\\$&");

/** The example around the last place where the code occurs in it. */
function splitExample(example: string, code: string) {
  const name = example.trim();
  const at = code.trim() ? name.toLowerCase().lastIndexOf(fold(code)) : -1;
  return at < 0 ? undefined : { before: name.slice(0, at), after: name.slice(at + code.trim().length) };
}

/** Matching ignores case, so the pattern names lowercase letters only. */
export function buildPattern(example: string, code: string) {
  const around = splitExample(example, code);
  if (!around || !codeShape.test(code.trim())) return;
  const allowed = marks.filter((mark) => code.includes(mark)).join("");
  return `^${escapeText(around.before)}(?P<code>[a-z0-9${allowed}]+)${escapeText(around.after)}$`;
}

/** Finds an example that gives exactly this pattern, or nothing if only the pattern can express it. */
export function readPattern(pattern: string, codes: string[]) {
  const parts = /^\^(.*)\(\?P<code>\[a-z0-9,?_?-?\]\+\)(.*)\$$/.exec(pattern);
  if (!parts) return;
  const [before, after] = parts.slice(1).map((text) => text.replace(/\\(.)/g, "$1"));
  const code = codes.find((c) => buildPattern(`${before}${c}${after}`, c) === pattern);
  return code ? { example: `${before}${code}${after}`, code } : undefined;
}

export function describePattern({ input, example, code }: MakerDraft) {
  const around = splitExample(example, code);
  if (!around || !buildPattern(example, code)) return;
  const names = input === "network_name" ? "network names" : "reported models";
  const kinds = ["letters", "digits", ...marks.filter((m) => code.includes(m)).map((m) => `${punctuation[m]}s`)];
  const made = new Intl.ListFormat("en-US").format(kinds);
  const { before, after } = around;
  if (!before && !after) {
    return `Matches all ${names} that have only ${made}. Set the network adapter maker, so that other devices don't match.`;
  }
  return `Matches ${names} that ${before ? `start with “${before}”, followed by` : "start with"} a code of ${made}${
    after ? `, and end with “${after}”` : ""}. Upper and lower case are the same.`;
}

// ── Known products and the rule ID ──────────────────────────────────────────

const sameName = (draft: MakerDraft) => ({ product }: EvidencerulesProductEntry) => product.kind === "hardware" &&
  fold(product.vendor) === fold(draft.maker) && fold(product.name) === fold(draft.family);
const isFamily = ({ source, product }: EvidencerulesProductEntry) =>
  source === "bundled" && product.kind === "hardware" && !product.model;

export function bundledFamily(draft: MakerDraft, products: EvidencerulesProductEntry[]) {
  return products.find((entry) => isFamily(entry) && sameName(draft)(entry))?.product;
}

/** Names to offer while the user types. */
export function knownNames(products: EvidencerulesProductEntry[], maker: string) {
  const unique = (names: (string | undefined)[]) => [...new Set(names.filter((n) => !!n).map(String))].sort((a, b) => a.localeCompare(b, "en"));
  const hardware = products.filter((p) => p.product.kind === "hardware");
  return {
    makers: unique(hardware.map((p) => p.product.vendor)),
    families: unique(hardware.filter((p) => isFamily(p) && fold(p.product.vendor) === fold(maker))
      .map((p) => p.product.name)),
  };
}

export function makerRuleId(maker: string, family: string, taken: Iterable<string>) {
  const slug = (text: string) => text.normalize("NFKD").replace(/\p{M}/gu, "").toLowerCase()
    .replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
  const [a, b] = [slug(maker), slug(family)];
  const name = ["local", ...(b === a || b.startsWith(`${a}-`) ? [] : [a]), b].filter(Boolean).join("-");
  const base = name === "local" ? "local-maker" : name;
  const used = new Set(taken);
  for (let n = 1; ; n++) {
    const suffix = n === 1 ? "" : `-${n}`;
    const id = base.slice(0, MAX_ID_BYTES - suffix.length).replace(/-$/, "") + suffix;
    if (!used.has(id)) return id;
  }
}

/** The local rule with a model list that defines this product, if it does. */
export function isMakerProduct(ruleId: string, productId = "") {
  return productId === ruleId ||
    (productId.startsWith(`${ruleId}-model-`) && /^[0-9a-f]{32}$/.test(productId.slice(`${ruleId}-model-`.length)));
}

// ── Between the form and the rule ───────────────────────────────────────────

export function makerDraft(table: EvidencerulesLocalModelTable | undefined, products: EvidencerulesProductEntry[]): MakerDraft {
  const known = products.find((p) => table?.family_id && p.product.id === table.family_id)?.product;
  const simple = table ? readPattern(table.pattern, table.rows.map((r) => r.code)) : undefined;
  return {
    maker: known?.vendor ?? table?.vendor ?? "",
    family: known?.name ?? table?.family ?? table?.family_id ?? "",
    input: table?.input ?? "network_name",
    example: simple?.example ?? "",
    code: simple?.code ?? "",
    pattern: table && !simple ? table.pattern : undefined,
    adapter: table?.adapter_brand ?? "",
    list: table ? modelText(table.rows) : "",
    source: table?.source ?? "",
    license: table?.license ?? "",
  };
}

export function makerTable(draft: MakerDraft, products: EvidencerulesProductEntry[]): EvidencerulesLocalModelTable {
  const known = bundledFamily(draft, products);
  const [adapter_brand, source, license] = [draft.adapter, draft.source, draft.license].map((text) => text.trim());
  return {
    ...(known ? { family_id: known.id } : { vendor: draft.maker.trim(), family: draft.family.trim() }),
    input: draft.input,
    pattern: draft.pattern?.trim() ?? buildPattern(draft.example, draft.code) ?? "",
    ...(adapter_brand && { adapter_brand }),
    ...(source && { source }),
    ...(license && { license }),
    rows: parseModels(draft.list).rows.map(({ code, model }) => ({ code, model })),
  };
}

// ── Problems ────────────────────────────────────────────────────────────────

function rowProblem({ code, model }: ModelRow, separator: string | RegExp, allowed: string | undefined) {
  if (!code) return "Enter a code before the model.";
  if (!model) {
    const mark = separator === "\t" ? "a tab" : separator === ";" ? "a semicolon" : "a comma or space";
    return `Enter a model after the code, with ${mark} between them.`;
  }
  if (typeof separator === "string" && model.includes(separator)) return "Use two columns only, the code and the model.";
  if (bytes(code) > MAX_CODE_BYTES) return `Use a code of up to ${MAX_CODE_BYTES} characters.`;
  if (!codeShape.test(code)) return `“${code}” isn't a code that Scanorama can read. ${codeRules}`;
  if (overLimit(model, MAX_NAME)) return `Use a model name of up to ${MAX_NAME} characters.`;
  const extra = allowed !== undefined && marks.find((mark) => code.includes(mark) && !allowed.includes(mark));
  if (extra) {
    const mark = `${punctuation[extra] === "underscore" ? "an" : "a"} ${punctuation[extra]}`;
    return `“${code}” has ${mark}, but the code in your example doesn't. Use an example that has one.`;
  }
}

function listProblems(draft: MakerDraft): Problem[] {
  const { rows, separator } = parseModels(draft.list);
  if (!rows.length) return [{ field: "list", message: "Enter at least one code and its model." }];
  if (rows.length > MAX_ROWS) {
    return [{ field: "list", message: `Use up to ${MAX_ROWS} lines. This list has ${rows.length}.` }];
  }
  const allowed = draft.pattern === undefined && buildPattern(draft.example, draft.code) ? draft.code : undefined;
  const lines = new Map<string, number>();
  return rows.flatMap((row) => {
    const earlier = lines.get(fold(row.code));
    if (!earlier) lines.set(fold(row.code), row.line);
    const message = rowProblem(row, separator, allowed) ??
      (earlier && `“${row.code}” is already on line ${earlier}.`);
    return message ? [{ field: "list" as const, line: row.line, message }] : [];
  });
}

function patternProblem({ pattern = "" }: MakerDraft) {
  if (!pattern.trim()) return "Enter a pattern.";
  if (bytes(pattern.trim()) > MAX_PATTERN_BYTES) return `Use a pattern of up to ${MAX_PATTERN_BYTES} characters.`;
  if (!/^\^.*\(\?P?<code>.+\).*\$$/.test(pattern.trim())) {
    return "Start the pattern with ^, end it with $ and mark the code with (?P<code>…).";
  }
}

function exampleProblem(draft: MakerDraft) {
  const example = draft.example.trim();
  if (!example) return "Enter an example.";
  if (draft.input === "network_name" && example.includes(".")) {
    return `Leave out the domain. Enter only “${example.split(".")[0]}”.`;
  }
  if (bytes(buildPattern(example, draft.code) ?? "") > MAX_PATTERN_BYTES) return "Use a shorter example.";
}

function codeProblem({ example, code }: MakerDraft) {
  if (!code.trim()) return "Enter the part of the example that is the code.";
  if (!codeShape.test(code.trim())) return codeRules;
  if (example.trim() && !splitExample(example, code)) return `“${code.trim()}” isn't in the example.`;
}

function sourceProblem(source: string) {
  const url = source.trim();
  if (!url) return;
  if (!URL.canParse(url) || new URL(url).protocol !== "https:") return "Enter a web address that starts with https://.";
  if (bytes(url) > MAX_SOURCE_BYTES) return "Use a shorter web address.";
}

/** Obvious problems, in the order of the fields. The server checks everything again. */
export function makerProblems(draft: MakerDraft, products: EvidencerulesProductEntry[], ownId?: string): Problem[] {
  const tooLong = (text: string) => overLimit(text, MAX_NAME) ? `Use up to ${MAX_NAME} characters.` : undefined;
  const clash = products.find((entry) => sameName(draft)(entry) && !isFamily(entry) &&
    !(ownId && isMakerProduct(ownId, entry.product.id)));
  const byField: [MakerField, string | undefined][] = [
    ["maker", draft.maker.trim() ? tooLong(draft.maker) : "Enter the maker."],
    ["family", !draft.family.trim() ? "Enter a product family." : tooLong(draft.family) ?? (clash &&
      (clash.source === "private" ? "You already added this. Edit that one, or use another name."
        : "This maker already has a product with this name. Use another name."))],
    ...(draft.pattern === undefined
      ? [["example", exampleProblem(draft)], ["code", codeProblem(draft)]] as [MakerField, string | undefined][]
      : [["pattern", patternProblem(draft)]] as [MakerField, string | undefined][]),
    ["adapter", tooLong(draft.adapter)],
  ];
  const details: [MakerField, string | undefined][] = [
    ["source", sourceProblem(draft.source)], ["license", tooLong(draft.license)],
  ];
  const problems = (items: typeof byField): Problem[] =>
    items.flatMap(([field, message]) => message ? [{ field, message }] : []);
  return [...problems(byField), ...listProblems(draft), ...problems(details)];
}

/** Puts the server's answer at the field and the line that the user sees. */
export function serverProblem(error: EvidencerulesRuleValidation, draft: MakerDraft): Problem | undefined {
  const fields: Record<string, MakerField> = {
    family: "family", family_id: "family", adapter_brand: "adapter", source: "source", license: "license",
    pattern: draft.pattern === undefined ? "example" : "pattern", input: "example",
    rows: "list", code: "list", model: "list",
  };
  const field = fields[error.field];
  if (!field) return;
  const text = error.message.charAt(0).toUpperCase() + error.message.slice(1);
  return {
    field, message: /[.!?]$/.test(text) ? text : `${text}.`,
    line: error.row ? parseModels(draft.list).rows[error.row - 1]?.line : undefined,
  };
}
