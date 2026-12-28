// Checks the color tokens as written in tokens.css: every accent palette is
// readable as text on every surface of its theme, its "on" color is readable
// on it, and it stays clear of the alert red (DESIGN 8.3, WCAG 2.1 AA). Every
// value is derived from Radix Colors by a rule written here (DECISIONS 176).
import { describe, expect, it } from "vitest";
import css from "./tokens.css?raw";
import { ACCENTS } from "../lib/theme";

type RGB = [number, number, number];

function hex(h: string): RGB {
  const v = h.replace("#", "");
  return [0, 2, 4].map((i) => parseInt(v.slice(i, i + 2), 16) / 255) as RGB;
}

function luminance([r, g, b]: RGB): number {
  const lin = (c: number) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}

function contrast(a: RGB, b: RGB): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number];
  return (hi + 0.05) / (lo + 0.05);
}

/** `fg` at `alpha` over `bg`: how a wash looks. */
function over(bg: RGB, fg: RGB, alpha: number): RGB {
  return bg.map((c, i) => c * (1 - alpha) + fg[i]! * alpha) as RGB;
}

function hueSat([r, g, b]: RGB): { hue: number; sat: number } {
  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  const d = max - min;
  const l = (max + min) / 2;
  const sat = d === 0 ? 0 : d / (1 - Math.abs(2 * l - 1));
  let hue = 0;
  if (d !== 0) {
    if (max === r) hue = ((g - b) / d) % 6;
    else if (max === g) hue = (b - r) / d + 2;
    else hue = (r - g) / d + 4;
  }
  return { hue: (hue * 60 + 360) % 360, sat };
}

/** The declarations of the first block whose selector is exactly `selector`. */
function block(selector: string): Record<string, string> {
  const at = css.indexOf(`${selector} {`);
  if (at < 0) throw new Error(`no block ${selector}`);
  const body = css.slice(at + selector.length + 2, css.indexOf("}", at));
  const out: Record<string, string> = {};
  for (const m of body.matchAll(/(--[\w-]+):\s*([^;]+);/g)) out[m[1]!] = m[2]!.trim();
  return out;
}

const SURFACES = ["--bg-sidebar", "--bg", "--bg-raised", "--bg-hover", "--bg-active"];
const dark = block(":root");
const light = block(':root[data-theme="light"]');
const media = block(':root:not([data-theme="dark"])');

const palettes = new Map<string, Record<string, string>>();
for (const m of css.matchAll(/\[data-accent="(\w+)"\]\s*\{([^}]*)\}/g)) {
  const vars: Record<string, string> = {};
  for (const d of m[2]!.matchAll(/(--[\w-]+):\s*([^;]+);/g)) vars[d[1]!] = d[2]!.trim();
  palettes.set(m[1]!, vars);
}

const THEMES = [
  { name: "dark", tokens: dark, color: "--accent-dark", on: "--accent-on-dark", wash: 0.09 },
  { name: "light", tokens: light, color: "--accent-light", on: "--accent-on-light", wash: 0.06 },
] as const;

describe("accent palettes", () => {
  it("has one for every accent in Settings, with Semper as the default", () => {
    expect([...palettes.keys()]).toEqual(ACCENTS.map((a) => a.id));
    expect(ACCENTS[0]).toEqual({ id: "semper", name: "Semper" });
    expect(css).toMatch(/:root,\s*\[data-accent="semper"\]\s*\{/);
  });

  for (const { id } of ACCENTS) {
    for (const t of THEMES) {
      it(`${id}, ${t.name}: readable as text on every surface and on an open ask, and its text is readable on it`, () => {
        const p = palettes.get(id)!;
        const accent = hex(p[t.color]!);
        for (const s of SURFACES) {
          expect(contrast(accent, hex(t.tokens[s]!)), `${id} on ${s}`).toBeGreaterThanOrEqual(4.5);
        }
        // An open ask's card: the wash over the canvas and over a raised surface.
        expect(contrast(accent, over(hex(t.tokens["--bg"]!), accent, t.wash))).toBeGreaterThanOrEqual(4.5);
        expect(contrast(accent, over(hex(t.tokens["--bg-raised"]!), accent, t.wash))).toBeGreaterThanOrEqual(4.5);
        // Counts and the primary button.
        expect(contrast(hex(p[t.on]!), accent)).toBeGreaterThanOrEqual(4.5);
      });

      it(`${id}, ${t.name}: stays clear of the alert red`, () => {
        const a = hueSat(hex(palettes.get(id)![t.color]!));
        const alert = hueSat(hex(t.tokens["--alert"]!));
        const apart = Math.min(Math.abs(a.hue - alert.hue), 360 - Math.abs(a.hue - alert.hue));
        // A near-gray accent (graphite) cannot be mistaken for red.
        if (a.sat > 0.25) expect(apart, `${id} hue is ${Math.round(apart)} degrees from the alert`).toBeGreaterThanOrEqual(30);
      });
    }
  }
});

describe("the light theme", () => {
  it("holds the same values whether the system or Settings asks for it", () => {
    for (const [k, v] of Object.entries(light)) expect(media[k], k).toBe(v);
    expect(Object.keys(media).sort()).toEqual(Object.keys(light).sort());
  });
});

describe("cards", () => {
  it("are a surface Semper already has, never a color of their own: raised in dark, the canvas in light (DECISIONS 190)", () => {
    expect(dark["--bg-card"]).toBe("var(--bg-raised)");
    expect(light["--bg-card"]).toBe("var(--bg)");
    expect(media["--bg-card"]).toBe("var(--bg)");
  });
});

describe("text", () => {
  for (const t of THEMES) {
    it(`${t.name}: every text color and the alert pass 4.5:1 on every surface`, () => {
      for (const fg of ["--fg", "--fg-2", "--fg-3", "--alert"]) {
        for (const s of SURFACES) {
          expect(contrast(hex(t.tokens[fg]!), hex(t.tokens[s]!)), `${fg} on ${s}`).toBeGreaterThanOrEqual(4.5);
        }
      }
      expect(contrast(hex(t.tokens["--fg-inverse"]!), hex(t.tokens["--fg"]!)), "--fg-inverse on --fg").toBeGreaterThanOrEqual(4.5);
    });
  }
});

/** color-mix(in srgb, `fg` pct%, `bg`) as an 8-bit hex. */
function mix(fg: string, pct: number, bg: string): string {
  const a = hex(fg);
  const b = hex(bg);
  return `#${a.map((c, i) => Math.round((c * pct + b[i]! * (100 - pct)) / 100 * 255).toString(16).padStart(2, "0")).join("")}`;
}

/*
 * Radix Colors 3.0.0 (MIT, THIRD_PARTY_NOTICES): the steps Semper uses, 1 to
 * 12 as Radix numbers them, dark and light. The palette is derived from them
 * (DECISIONS 176).
 */
type Scale = readonly string[];
const RADIX: Record<"dark" | "light", Record<string, Scale>> = {
  dark: {
    slate: ["#111113", "#18191b", "#212225", "#272a2d", "#2e3135", "#363a3f", "#43484e", "#5a6169", "#696e77", "#777b84", "#b0b4ba", "#edeef0"],
    indigo: ["#11131f", "#141726", "#182449", "#1d2e62", "#253974", "#304384", "#3a4f97", "#435db1", "#3e63dd", "#5472e4", "#9eb1ff", "#d6e1ff"],
    teal: ["#0d1514", "#111c1b", "#0d2d2a", "#023b37", "#084843", "#145750", "#1c6961", "#207e73", "#12a594", "#0eb39e", "#0bd8b6", "#adf0dd"],
    green: ["#0e1512", "#121b17", "#132d21", "#113b29", "#174933", "#20573e", "#28684a", "#2f7c57", "#30a46c", "#33b074", "#3dd68c", "#b1f1cb"],
    amber: ["#16120c", "#1d180f", "#302008", "#3f2700", "#4d3000", "#5c3d05", "#714f19", "#8f6424", "#ffc53d", "#ffd60a", "#ffca16", "#ffe7b3"],
    pink: ["#191117", "#21121d", "#37172f", "#4b143d", "#591c47", "#692955", "#833869", "#a84885", "#d6409f", "#de51a8", "#ff8dcc", "#fdd1ea"],
    red: ["#191111", "#201314", "#3b1219", "#500f1c", "#611623", "#72232d", "#8c333a", "#b54548", "#e5484d", "#ec5d5e", "#ff9592", "#ffd1d9"],
  },
  light: {
    slate: ["#fcfcfd", "#f9f9fb", "#f0f0f3", "#e8e8ec", "#e0e1e6", "#d9d9e0", "#cdced6", "#b9bbc6", "#8b8d98", "#80838d", "#60646c", "#1c2024"],
    indigo: ["#fdfdfe", "#f7f9ff", "#edf2fe", "#e1e9ff", "#d2deff", "#c1d0ff", "#abbdf9", "#8da4ef", "#3e63dd", "#3358d4", "#3a5bc7", "#1f2d5c"],
    teal: ["#fafefd", "#f3fbf9", "#e0f8f3", "#ccf3ea", "#b8eae0", "#a1ded2", "#83cdc1", "#53b9ab", "#12a594", "#0d9b8a", "#008573", "#0d3d38"],
    green: ["#fbfefc", "#f4fbf6", "#e6f6eb", "#d6f1df", "#c4e8d1", "#adddc0", "#8eceaa", "#5bb98b", "#30a46c", "#2b9a66", "#218358", "#193b2d"],
    amber: ["#fefdfb", "#fefbe9", "#fff7c2", "#ffee9c", "#fbe577", "#f3d673", "#e9c162", "#e2a336", "#ffc53d", "#ffba18", "#ab6400", "#4f3422"],
    pink: ["#fffcfe", "#fef7fb", "#fee9f5", "#fbdcef", "#f6cee7", "#efbfdd", "#e7acd0", "#dd93c2", "#d6409f", "#cf3897", "#c2298a", "#651249"],
    red: ["#fffcfc", "#fff7f7", "#feebec", "#ffdbdc", "#ffcdce", "#fdbdbe", "#f4a9aa", "#eb8e90", "#e5484d", "#dc3e42", "#ce2c31", "#641723"],
  },
};
const step = (theme: "dark" | "light", hue: string, n: number) => RADIX[theme][hue]![n - 1]!;

/** Passes 4.5:1 on every surface of the theme and, with a wash, on an open ask's card. */
function readable(color: string, tokens: Record<string, string>, wash?: number): boolean {
  const c = hex(color);
  if (SURFACES.some((s) => contrast(c, hex(tokens[s]!)) < 4.5)) return false;
  if (wash === undefined) return true;
  return ["--bg", "--bg-raised"].every((s) => contrast(c, over(hex(tokens[s]!), c, wash)) >= 4.5);
}

/** A hue's step 11, moved toward its step 12 in 5% steps until it is readable: the fewest steps that pass. */
function towardTwelve(theme: (typeof THEMES)[number], hue: string, wash?: number): string {
  const s = theme.name;
  for (let pct = 0; pct <= 100; pct += 5) {
    const c = mix(step(s, hue, 12), pct, step(s, hue, 11));
    if (readable(c, theme.tokens, wash)) return c;
  }
  throw new Error(`${hue} never passes in ${s}`);
}

const ACCENT_HUES: Record<string, string> = { semper: "indigo", teal: "teal", green: "green", amber: "amber", rose: "pink" };

/*
 * Semper's values before DECISIONS 176, which DECISIONS 117 had taken from
 * Grok Bot's app. None may come back.
 */
const BEFORE_176 = [
  "#0e0e0e", "#161616", "#1f1f1f", "#232323", "#282828", "#2c2c2c", "#f5f5f5", "#a9a9a9", "#8e8e8e", "#121212",
  "#ff6463", "rgba(255, 100, 99, 0.08)", "rgba(255, 100, 99, 0.38)", "rgba(0, 0, 0, 0.7)",
  "#ffffff", "#f1f1f1", "#e8e8e8", "#e4e4e4", "#ededed", "#1c1c1c", "#575757", "#656565", "#fcfcfc",
  "#ad1f2a", "rgba(173, 31, 42, 0.05)", "rgba(173, 31, 42, 0.35)", "rgba(0, 0, 0, 0.5)",
  "#4d9bff", "#085ab2", "#00b7a2", "#007062", "#00ba69", "#00723e", "#e28600", "#905300", "#c1c1c1", "#525252",
];

describe("the palette is Semper's own, from Radix Colors (DECISIONS 176)", () => {
  it("dark: slate 1 to 5 for the surfaces, 4 and 5 for the hairlines, 12 and 11 for text, the quiet text halfway to 10", () => {
    expect(dark["--bg-sidebar"]).toBe(step("dark", "slate", 1));
    expect(dark["--bg"]).toBe(step("dark", "slate", 2));
    expect(dark["--bg-raised"]).toBe(step("dark", "slate", 3));
    expect(dark["--bg-hover"]).toBe(step("dark", "slate", 4));
    expect(dark["--bg-active"]).toBe(step("dark", "slate", 5));
    expect(dark["--line"]).toBe(step("dark", "slate", 4));
    expect(dark["--line-strong"]).toBe(step("dark", "slate", 5));
    expect(dark["--fg"]).toBe(step("dark", "slate", 12));
    expect(dark["--fg-2"]).toBe(step("dark", "slate", 11));
    // Step 10 fails 4.5:1 on the selected row; halfway between 11 and 10 passes.
    expect(dark["--fg-3"]).toBe(mix(step("dark", "slate", 11), 50, step("dark", "slate", 10)));
    expect(dark["--fg-inverse"]).toBe(step("dark", "slate", 1));
    expect(dark["--bg-overlay"]).toBe("rgba(0, 0, 0, 0.6)");
    expect(dark["--alert"]).toBe(towardTwelve(THEMES[0], "red"));
  });

  it("light: the canvas is slate 1 and the sidebar 2, then 3 to 5; text 12, then 11 a quarter of the way to 12, then 11", () => {
    expect(light["--bg"]).toBe(step("light", "slate", 1));
    expect(light["--bg-sidebar"]).toBe(step("light", "slate", 2));
    expect(light["--bg-raised"]).toBe(step("light", "slate", 3));
    expect(light["--bg-hover"]).toBe(step("light", "slate", 4));
    expect(light["--bg-active"]).toBe(step("light", "slate", 5));
    expect(light["--line"]).toBe(step("light", "slate", 4));
    expect(light["--line-strong"]).toBe(step("light", "slate", 5));
    expect(light["--fg"]).toBe(step("light", "slate", 12));
    // Step 11 is the lightest text that passes on the selected row, so it is the quiet one.
    expect(light["--fg-2"]).toBe(mix(step("light", "slate", 12), 25, step("light", "slate", 11)));
    expect(light["--fg-3"]).toBe(step("light", "slate", 11));
    expect(light["--fg-inverse"]).toBe(step("light", "slate", 1));
    expect(light["--bg-overlay"]).toBe("rgba(0, 0, 0, 0.4)");
    expect(light["--alert"]).toBe(towardTwelve(THEMES[1], "red"));
  });

  it("the alert's wash and line are the alert at 8% and 38% in dark, 5% and 35% in light", () => {
    const rgba = (h: string, a: number) => `rgba(${hex(h).map((c) => Math.round(c * 255)).join(", ")}, ${a})`;
    expect(dark["--alert-wash"]).toBe(rgba(dark["--alert"]!, 0.08));
    expect(dark["--alert-line"]).toBe(rgba(dark["--alert"]!, 0.38));
    expect(light["--alert-wash"]).toBe(rgba(light["--alert"]!, 0.05));
    expect(light["--alert-line"]).toBe(rgba(light["--alert"]!, 0.35));
  });

  it("each accent is its hue's step 11, moved toward 12 only where AA needs it; graphite is halfway between slate 11 and 12; the text on each is slate 1", () => {
    for (const t of THEMES) {
      for (const [id, hue] of Object.entries(ACCENT_HUES)) {
        expect(palettes.get(id)![t.color], `${id} ${t.name}`).toBe(towardTwelve(t, hue, t.wash));
      }
      expect(palettes.get("graphite")![t.color]).toBe(mix(step(t.name, "slate", 12), 50, step(t.name, "slate", 11)));
      for (const { id } of ACCENTS) expect(palettes.get(id)![t.on], `${id} ${t.name}`).toBe(step(t.name, "slate", 1));
    }
  });

  it("keeps none of the values from before", () => {
    const values = [dark, light, media, ...palettes.values()].flatMap((b) => Object.values(b).map((v) => v.toLowerCase()));
    for (const old of BEFORE_176) expect(values, old).not.toContain(old);
  });
});
