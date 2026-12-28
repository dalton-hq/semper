import { describe, expect, it } from "vitest";
import { continueList, listBlocks, startBullet } from "./lists";

/** The text with the edit applied, and "|" where the caret lands. */
function apply(text: string, caret: number, end = caret): string | undefined {
  const e = continueList(text, caret, end);
  if (!e) return undefined;
  const out = text.slice(0, e.from) + e.insert + text.slice(e.to);
  const at = e.from + e.insert.length;
  return `${out.slice(0, at)}|${out.slice(at)}`;
}

/** "|" marks the caret in `marked`. */
function at(marked: string): [string, number] {
  const i = marked.indexOf("|");
  return [marked.slice(0, i) + marked.slice(i + 1), i];
}

describe("continueList", () => {
  it.each([
    ["dash item", "- buy milk|", "- buy milk\n- |"],
    ["star item", "* one|", "* one\n* |"],
    ["bullet item", "• one|", "• one\n• |"],
    ["second line of a list", "- one\n- two|", "- one\n- two\n- |"],
    ["numbered item counts up", "1. first|", "1. first\n2. |"],
    ["numbered with a paren", "9) ninth|", "9) ninth\n10) |"],
    ["keeps the indent", "  - nested|", "  - nested\n  - |"],
    ["splits the item at the caret", "- buy |milk", "- buy \n- |milk"],
    ["text before the list", "Plan:\n- a|", "Plan:\n- a\n- |"],
  ])("%s", (_, marked, want) => {
    const [text, caret] = at(marked);
    expect(apply(text, caret)).toBe(want);
  });

  it.each([
    ["dash", "- one\n- |", "- one\n|"],
    ["number", "1. one\n2. |", "1. one\n|"],
    ["indented", "  - |", "|"],
  ])("an empty %s item ends the list", (_, marked, want) => {
    const [text, caret] = at(marked);
    expect(apply(text, caret)).toBe(want);
  });

  it("replaces a selection inside the item", () => {
    const text = "- buy milk now";
    expect(apply(text, 6, 10)).toBe("- buy \n- | now");
  });

  it.each([
    ["plain text", "hello|"],
    ["a dash with no space", "-not a list|"],
    ["a year with a dot", "2026. was long|"],
    ["the caret before the marker", "|- one"],
    ["the caret inside the marker", "1|. one"],
    ["a selection across lines", "- one\n- two"],
  ])("leaves %s alone", (_, marked) => {
    if (marked.includes("|")) {
      const [text, caret] = at(marked);
      expect(continueList(text, caret, caret)).toBeUndefined();
    } else {
      expect(continueList(marked, 2, marked.length)).toBeUndefined();
    }
  });
});

describe("listBlocks", () => {
  it("is one text block when there is no list", () => {
    expect(listBlocks("hi\nthere")).toEqual([{ kind: "text", text: "hi\nthere" }]);
  });

  it("reads dash lines as one list", () => {
    const text = '- lets keep to "the first two or three"\n- for the ones with a price ';
    expect(listBlocks(text)).toEqual([{ kind: "list", ordered: false, start: 1, items: ['lets keep to "the first two or three"', "for the ones with a price"] }]);
  });

  it("keeps the text around a list", () => {
    expect(listBlocks("Plan:\n- a\n- b\nThanks")).toEqual([
      { kind: "text", text: "Plan:" },
      { kind: "list", ordered: false, start: 1, items: ["a", "b"] },
      { kind: "text", text: "Thanks" },
    ]);
  });

  it("reads numbered lines as an ordered list from their first number", () => {
    expect(listBlocks("3. c\n4. d")).toEqual([{ kind: "list", ordered: true, start: 3, items: ["c", "d"] }]);
  });

  it("starts a new list when the kind changes", () => {
    expect(listBlocks("- a\n1. b")).toEqual([
      { kind: "list", ordered: false, start: 1, items: ["a"] },
      { kind: "list", ordered: true, start: 1, items: ["b"] },
    ]);
  });

  it("drops the blank lines that only separate blocks", () => {
    expect(listBlocks("Plan:\n\n- a\n\nThanks")).toEqual([
      { kind: "text", text: "Plan:" },
      { kind: "list", ordered: false, start: 1, items: ["a"] },
      { kind: "text", text: "Thanks" },
    ]);
  });

  it("leaves an empty marker as text", () => {
    expect(listBlocks("- ")).toEqual([{ kind: "text", text: "- " }]);
  });
});

describe("startBullet", () => {
  /** The text after a space typed at the caret, and "|" where the caret lands. */
  function space(marked: string): string | undefined {
    const [text, caret] = at(marked);
    const e = startBullet(text, caret, caret);
    if (!e) return undefined;
    const out = text.slice(0, e.from) + e.insert + text.slice(e.to);
    const end = e.from + e.insert.length;
    return `${out.slice(0, end)}|${out.slice(end)}`;
  }

  it.each([
    ["a dash", "-|", "• |"],
    ["a star", "*|", "• |"],
    ["a dash on a later line", "Plan:\n-|", "Plan:\n• |"],
    ["an indented dash", "  -|", "  • |"],
  ])("turns %s at the start of a line into a bullet", (_, marked, want) => {
    expect(space(marked)).toBe(want);
  });

  it.each([
    ["a dash inside a sentence", "well -|"],
    ["two dashes", "--|"],
    ["a dash already followed by a space", "- |"],
    ["plain text", "hi|"],
  ])("leaves %s alone", (_, marked) => {
    expect(space(marked)).toBeUndefined();
  });

  it("leaves a selection alone", () => {
    expect(startBullet("-abc", 1, 3)).toBeUndefined();
  });
});
