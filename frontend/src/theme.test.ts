/// <reference types="node" />
import { readFileSync } from "node:fs";
import { describe, it, expect, afterEach } from "vitest";
import { compile } from "tailwindcss";

// Read from disk: with `css: false`, vitest empties stylesheet imports.
const globals = readFileSync("src/globals.css", "utf8");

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
