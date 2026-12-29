// Checks the app's stylesheet as written: its colors come only from
// tokens.css (DESIGN 8.3), and the visual polish of DECISIONS 190 holds:
// cards sit on the card surface, a link's host and a run's "inferred" are
// quiet words rather than chips, and a day is a word, not a pill.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

// Read from disk, relative to web/ where Vitest runs: the tests stub every
// stylesheet but tokens.css (vite.config.ts), and processing this one in
// jsdom would slow every test that renders the app.
const css = readFileSync("src/theme/app.css", "utf8");

/** The declarations of the first rule whose selector is exactly `selector`. */
function rule(selector: string): Record<string, string> {
  const at = css.indexOf(`\n${selector} {`);
  if (at < 0) throw new Error(`no rule ${selector}`);
  const body = css.slice(css.indexOf("{", at) + 1, css.indexOf("}", at));
  const out: Record<string, string> = {};
  for (const m of body.matchAll(/([\w-]+):\s*([^;]+);/g)) out[m[1]!] = m[2]!.trim();
  return out;
}

describe("app.css", () => {
  it("writes no color of its own: every color is a token", () => {
    expect(css.length).toBeGreaterThan(1000);
    const literals = css.replace(/\/\*[\s\S]*?\*\//g, "").match(/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/g) ?? [];
    expect(literals).toEqual([]);
  });

  it("puts cards, the composers and what a run made on the card surface, edged by the stronger hairline", () => {
    for (const sel of [".card", ".inbox-card", ".composer", ".launcher-box", ".artifact", ".artifact-group", ".sent-card", ".msg-file", ".jump-box"]) {
      const r = rule(sel);
      expect(r.background, sel).toBe("var(--bg-card)");
      expect(r.border, sel).toBe("1px solid var(--line-strong)");
    }
  });

  it("draws a link's host, a run's inferred and the day as quiet words, never as chips", () => {
    for (const sel of [".link-host", ".day span"]) {
      const r = rule(sel);
      expect(r.background, sel).toBeUndefined();
      expect(r.border, sel).toBeUndefined();
    }
    const word = rule(".run-inferred,\n.run-summary .tag");
    expect(word.border).toBe("0");
    expect(word.color).toBe("var(--fg-3)");
  });

  it("moves nothing smoothly for ever: a small ring that pulsed all day took a tenth of a processor core (DECISIONS 361)", () => {
    const moving = [...css.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/\banimation:\s*([^;]+);/g)].map((m) => m[1]!);
    expect(moving.length).toBeGreaterThan(1);
    for (const m of moving) if (/\binfinite\b/.test(m)) expect(m).toMatch(/\bsteps\(/);
    expect(css).toMatch(/\[data-away\] \.light-shape::after \{\s*animation-play-state: paused;/);
  });

  it("keeps the words that say why Send is off on a phone, and leaves out only the tips", () => {
    expect(rule("  .hint-shortcuts,\n  .sb-link .kbd,\n  .sb-new .kbd").display).toBe("none");
    expect(css).not.toMatch(/\n {2}\.(composer|launcher)-hint,/);
  });

  it("lets the @ and / lists open out of the message box, which scrolls on a short screen", () => {
    expect(rule(".composer-wrap")["overflow-y"]).toBe("auto");
    expect(rule(".composer-wrap:has(.box-picker)").overflow).toBe("visible");
    // And never past the top of a phone held sideways.
    expect(rule(".box-picker .picker-list")["max-height"]).toBe("min(300px, calc(100dvh - 140px))");
  });

  it("shows the composer's focus as one hairline in the quiet text color, not a doubled ring", () => {
    for (const sel of [".composer:focus-within", ".launcher-box:focus-within"]) {
      const r = rule(sel);
      expect(r["border-color"], sel).toBe("var(--fg-3)");
      expect(r.outline, sel).toBeUndefined();
    }
  });
});
