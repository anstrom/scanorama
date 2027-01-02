/// <reference types="node" />
import { readFileSync } from "node:fs";
import { describe, it, expect, afterEach } from "vitest";
import { compile } from "tailwindcss";
import { createElement } from "react";
import { render, screen } from "@testing-library/react";
import { Button } from "./components/button";

// Read from disk: with `css: false`, vitest empties stylesheet imports.
const globals = readFileSync("src/globals.css", "utf8");
const terminal = readFileSync("src/theme-terminal.css", "utf8");

const sources = import.meta.glob(["./**/*.tsx", "!./**/*.test.tsx"], {
  query: "?raw",
  import: "default",
  eager: true,
}) as Record<string, string>;

/** The declarations of the first rule that starts with opener. */
function block(css: string, opener: string): string {
  const start = css.indexOf(`${opener} {`);
  expect(start, `${opener} rule`).toBeGreaterThanOrEqual(0);
  return css.slice(start, css.indexOf("}", start));
}

/** Color and font tokens a block sets. --font-mono is the same in every theme. */
function tokens(css: string): string[] {
  return [...css.matchAll(/^\s*(--(?:color|font)-[\w-]+)\s*:/gm)]
    .map((match) => match[1])
    .filter((name) => name !== "--font-mono");
}

describe("Native controls", () => {
  it.each([
    ["the default dark theme", globals, "html", "dark"],
    ["the light theme", globals, '[data-theme="light"]', "light"],
    ["the Terminal theme", terminal, '[data-theme="terminal"]', "dark"],
  ])("follow %s", (_name, css, opener, scheme) => {
    expect(block(css, opener)).toContain(`color-scheme: ${scheme};`);
  });
});

describe("Terminal theme", () => {
  it("gives every color and font token its own value", () => {
    const base = tokens(block(globals, "@theme"));
    const own = tokens(block(terminal, '[data-theme="terminal"]'));

    expect(base.length).toBeGreaterThan(10);
    expect(base.filter((name) => !own.includes(name))).toEqual([]);
  });

  it("glows the fill that primary buttons use", () => {
    render(createElement(Button, null, "Run"));
    const fills = [...screen.getByRole("button").classList].filter((name) => /^bg-/.test(name));
    const glowing = [...terminal.matchAll(/\[data-theme="terminal"\] \.(bg-[\w-]+) \{\s*box-shadow/g)];

    expect(fills).not.toEqual([]);
    expect(glowing.map((match) => match[1])).toEqual(expect.arrayContaining(fills));
  });

  it("keeps its glow in a layer, so focus rings and drop shadows still win", () => {
    const layer = terminal.indexOf("@layer components {");

    expect(layer).toBeGreaterThan(0);
    expect(terminal.slice(0, layer)).not.toMatch(/box-shadow\s*:/);
  });

  // Fills and text often sit on different lines, so no white text at all.
  it("uses the on-action and on-danger tokens instead of white text", () => {
    const offenders = Object.entries(sources)
      .filter(([, source]) => /\btext-white\b/.test(source))
      .map(([file]) => file);

    expect(offenders).toEqual([]);
  });
});

describe("dark: variant", () => {
  afterEach(() => document.documentElement.removeAttribute("data-theme"));

  it.each([
    { theme: null, applies: true },
    { theme: "terminal", applies: true },
    { theme: "light", applies: false },
  ])("applies=$applies when data-theme is $theme", async ({ theme, applies }) => {
    const variant = globals.match(/@custom-variant dark [^;]+;/)?.[0] ?? "";
    const css = (await compile(`${variant}\n@tailwind utilities;`)).build(["dark:underline"]);
    const selector = css.match(/^(\.dark.*?)\s*\{/m)?.[1];
    expect(selector, css).toBeDefined();

    if (theme) document.documentElement.setAttribute("data-theme", theme);
    const element = document.body.appendChild(document.createElement("span"));
    element.className = "dark:underline";

    expect(element.matches(selector!)).toBe(applies);
    element.remove();
  });
});
