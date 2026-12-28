// Checks thread.css as written (DECISIONS 214 to 217): its colors come only
// from tokens.css, and a found word is bold, never the needs-you color.
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const css = readFileSync("src/theme/thread.css", "utf8");

function rule(selector: string): Record<string, string> {
  const at = css.indexOf(`\n${selector} {`);
  if (at < 0) throw new Error(`no rule ${selector}`);
  const body = css.slice(css.indexOf("{", at) + 1, css.indexOf("}", at));
  const out: Record<string, string> = {};
  for (const m of body.matchAll(/([\w-]+):\s*([^;]+);/g)) out[m[1]!] = m[2]!.trim();
  return out;
}

describe("thread.css", () => {
  it("writes no color of its own: every color is a token", () => {
    const literals = css.replace(/\/\*[\s\S]*?\*\//g, "").match(/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/g) ?? [];
    expect(literals).toEqual([]);
  });

  it("never takes the needs-you color: a match is bold, a found message a quiet hairline", () => {
    expect(css).not.toMatch(/--needs|--accent/);
    const mark = rule(".thread-search-text mark");
    expect(mark.background).toBe("none");
    expect(mark["font-weight"]).toBe("600");
    expect(rule("[data-found]").outline).toBe("1px solid var(--fg-3)");
  });

  it("keeps the work line in the quiet text color", () => {
    expect(rule(".run-work").color).toBe("var(--fg-3)");
    expect(rule(".thread-next").color).toBe("var(--fg-3)");
  });
});
