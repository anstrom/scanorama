import { useState, useLayoutEffect } from "react";

export const THEMES = ["light", "dark", "terminal"] as const;

export type Theme = (typeof THEMES)[number];

const STORAGE_KEY = "theme";
const LIGHT_QUERY = "(prefers-color-scheme: light)";
const DATA_ATTR = "data-theme";

// Dark is the stylesheet's default, so it is the one theme without the attribute.
function applyTheme(theme: Theme): void {
  if (theme === "dark") {
    document.documentElement.removeAttribute(DATA_ATTR);
  } else {
    document.documentElement.setAttribute(DATA_ATTR, theme);
  }
}

function getInitialTheme(): Theme {
  const stored = globalThis.localStorage?.getItem(STORAGE_KEY);
  const known = THEMES.find((theme) => theme === stored);
  if (known) return known;
  return window.matchMedia(LIGHT_QUERY).matches ? "light" : "dark";
}

export interface UseThemeResult {
  theme: Theme;
  setTheme: (next: Theme) => void;
}

export function useTheme(): UseThemeResult {
  const [theme, setThemeState] = useState<Theme>(() => getInitialTheme());

  // Before paint, so a saved theme does not flash the default one first.
  useLayoutEffect(() => {
    applyTheme(theme);
  }, [theme]);

  function setTheme(next: Theme): void {
    setThemeState(next);
    globalThis.localStorage?.setItem(STORAGE_KEY, next);
  }

  return { theme, setTheme };
}
