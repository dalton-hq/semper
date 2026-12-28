import { describe, expect, it } from "vitest";
import vectors from "../../../testdata/deeplinks/grokbot.json";
import { grokBotPromptLink, linkText } from "./deeplinks";

// The same table the daemon's builder is tested against
// (internal/provider/grokofficial/deeplink_test.go), so both make the same links.
describe("Grok Bot's documented deep link", () => {
  it("has the whole table", () => {
    expect(vectors.length).toBeGreaterThanOrEqual(15);
  });
  for (const v of vectors as { name: string; id: string; text: string; link?: string; error?: string; length?: number }[]) {
    it(v.name, () => {
      const got = grokBotPromptLink(v.id, v.text);
      if (v.error) {
        expect(got).toEqual({ ok: false, reason: v.error });
        return;
      }
      expect(got).toEqual({ ok: true, url: v.link });
      if (got.ok) {
        expect(got.url.length).toBe(v.length);
        expect(got.url.startsWith("grokbot://app/v1/prompt?id=")).toBe(true);
      }
    });
  }

  it("fills in text on one line", () => {
    expect(linkText("one\ntwo\tthree\u0085four")).toBe("one two three four");
  });
});
