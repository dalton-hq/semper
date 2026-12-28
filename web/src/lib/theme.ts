// The theme and the accent, kept per browser. The theme follows the system
// (the default), or is always dark or light; the accent is one of six
// palettes, "semper" by default. tokens.css reads `data-theme` and
// `data-accent` on the root element; main.tsx sets both before the first paint.
import { useCallback, useState } from "react";

export type ThemePref = "system" | "dark" | "light";

export const THEME_PREFS: readonly ThemePref[] = ["system", "dark", "light"];

const THEME_KEY = "semper.theme";

export function readTheme(): ThemePref {
  try {
    const v = window.localStorage.getItem(THEME_KEY);
    return v === "dark" || v === "light" ? v : "system";
  } catch {
    return "system";
  }
}

/** Sets the theme on the page. "system" leaves it to prefers-color-scheme. */
export function applyTheme(pref: ThemePref, root: HTMLElement = document.documentElement): void {
  if (pref === "system") delete root.dataset.theme;
  else root.dataset.theme = pref;
}

function writeTheme(pref: ThemePref): void {
  try {
    if (pref === "system") window.localStorage.removeItem(THEME_KEY);
    else window.localStorage.setItem(THEME_KEY, pref);
  } catch {
    // Storage is blocked: the theme holds until the page reloads.
  }
}

/** The theme and a setter that applies and keeps it. */
export function useTheme(): [ThemePref, (pref: ThemePref) => void] {
  const [pref, setPref] = useState(readTheme);
  const set = useCallback((next: ThemePref) => {
    setPref(next);
    writeTheme(next);
    applyTheme(next);
  }, []);
  return [pref, set];
}

export type Accent = "semper" | "teal" | "green" | "amber" | "rose" | "graphite";

/** The accents in Settings, in order, with their names. */
export const ACCENTS: readonly { id: Accent; name: string }[] = [
  { id: "semper", name: "Semper" },
  { id: "teal", name: "Teal" },
  { id: "green", name: "Green" },
  { id: "amber", name: "Amber" },
  { id: "rose", name: "Rose" },
  { id: "graphite", name: "Graphite" },
];

const ACCENT_KEY = "semper.accent";

function isAccent(v: string | null): v is Accent {
  return ACCENTS.some((a) => a.id === v);
}

export function readAccent(): Accent {
  try {
    const v = window.localStorage.getItem(ACCENT_KEY);
    return isAccent(v) ? v : "semper";
  } catch {
    return "semper";
  }
}

export function applyAccent(accent: Accent, root: HTMLElement = document.documentElement): void {
  root.dataset.accent = accent;
}

function writeAccent(accent: Accent): void {
  try {
    if (accent === "semper") window.localStorage.removeItem(ACCENT_KEY);
    else window.localStorage.setItem(ACCENT_KEY, accent);
  } catch {
    // Storage is blocked: the accent holds until the page reloads.
  }
}

/** The accent and a setter that applies and keeps it. */
export function useAccent(): [Accent, (accent: Accent) => void] {
  const [accent, setAccentState] = useState(readAccent);
  const set = useCallback((next: Accent) => {
    setAccentState(next);
    writeAccent(next);
    applyAccent(next);
  }, []);
  return [accent, set];
}
