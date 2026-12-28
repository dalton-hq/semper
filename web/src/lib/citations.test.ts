import { afterEach, describe, expect, it } from "vitest";
import {
  MAX_CITATIONS,
  addCitation,
  citeWords,
  clearAllCitations,
  clearCitations,
  getCitations,
  removeCitation,
  restoreCitations,
  splitQuotes,
  withCitations,
  type Citation,
} from "./citations";

function cite(over: Partial<Citation> = {}): Citation {
  const source = over.source ?? "m:e1";
  const start = over.start ?? 0;
  const end = over.end ?? 10;
  return { id: `${source}@${start}-${end}`, source, runId: "r1", text: "the words", comment: "", start, end, ...over };
}

afterEach(() => clearAllCitations());

describe("withCitations", () => {
  it("sends the message alone when nothing is cited", () => {
    expect(withCitations([], "Ship it")).toBe("Ship it");
  });

  it("puts each quote before the message, its comment under it", () => {
    const text = withCitations([cite({ text: "Two incidents this week" }), cite({ id: "b", text: "memory limits", comment: "Is this the pool?" })], "Look into both.");
    expect(text).toBe("> Two incidents this week\n\n> memory limits\n\nIs this the pool?\n\nLook into both.");
  });

  it("quotes every line, and a blank line inside the words as a bare mark", () => {
    expect(withCitations([cite({ text: "  first line\r\nsecond line\n\n\n\nafter a gap  " })], "")).toBe("> first line\n> second line\n>\n> after a gap");
  });

  it("names the member who wrote the words in a group chat", () => {
    expect(withCitations([cite({ text: "I filed both.", author: "triage" })], "Thanks")).toBe("triage wrote:\n> I filed both.\n\nThanks");
  });

  it("sends citations alone, with no message after them", () => {
    expect(withCitations([cite({ text: "x", comment: "  why?  " })], "   ")).toBe("> x\n\nwhy?");
  });
});

describe("citeWords", () => {
  it("keeps short words whole, on one line", () => {
    expect(citeWords("Two incidents\nthis week")).toBe("Two incidents this week");
  });

  it("cuts long words at a word, with an ellipsis", () => {
    expect(citeWords("Linked both to the open issue about worker memory, so the fix has one place.", 40)).toBe("Linked both to the open issue about…");
  });
});

describe("splitQuotes", () => {
  it("finds the quotes in a sent message", () => {
    expect(splitQuotes("> a\n> b\n\nmy comment\n\n> c\n\nthe message")).toEqual([
      { kind: "quote", text: "a\nb" },
      { kind: "text", text: "my comment" },
      { kind: "quote", text: "c" },
      { kind: "text", text: "the message" },
    ]);
  });

  it("gives each paragraph between quotes its own part", () => {
    expect(splitQuotes("blog wrote:\n> a\n\nWhy?\n\nsocial wrote:\n> b\n\nGo")).toEqual([
      { kind: "text", text: "blog wrote:" },
      { kind: "quote", text: "a" },
      { kind: "text", text: "Why?" },
      { kind: "text", text: "social wrote:" },
      { kind: "quote", text: "b" },
      { kind: "text", text: "Go" },
    ]);
  });

  it("leaves a message without quotes as it is", () => {
    expect(splitQuotes("plain\n\ntext")).toEqual([{ kind: "text", text: "plain\n\ntext" }]);
  });

  it("keeps a bare mark as a blank line inside the quote", () => {
    expect(splitQuotes(">a\n>\n> b")).toEqual([{ kind: "quote", text: "a\n\nb" }]);
  });
});

describe("the citations of a draft", () => {
  it("adds, updates the same words, and removes", () => {
    expect(addCitation("k", cite())).toBe("added");
    expect(addCitation("k", cite({ comment: "now with a comment" }))).toBe("updated");
    expect(getCitations("k").map((c) => c.comment)).toEqual(["now with a comment"]);
    expect(addCitation("k", cite({ start: 20, end: 30 }))).toBe("added");
    removeCitation("k", "m:e1@0-10");
    expect(getCitations("k").map((c) => c.id)).toEqual(["m:e1@20-30"]);
    clearCitations("k");
    expect(getCitations("k")).toEqual([]);
  });

  it("keeps each agent's apart", () => {
    addCitation("a", cite());
    expect(getCitations("b")).toEqual([]);
  });

  it(`takes at most ${MAX_CITATIONS}`, () => {
    for (let i = 0; i < MAX_CITATIONS; i++) expect(addCitation("k", cite({ start: i * 10, end: i * 10 + 5 }))).toBe("added");
    expect(addCitation("k", cite({ start: 500, end: 510 }))).toBe("full");
    expect(getCitations("k")).toHaveLength(MAX_CITATIONS);
    // The same words can still take a new comment.
    expect(addCitation("k", cite({ start: 0, end: 5, comment: "edit" }))).toBe("updated");
  });

  it("puts undone citations back first, without twins", () => {
    addCitation("k", cite({ start: 40, end: 50 }));
    restoreCitations("k", [cite(), cite({ start: 40, end: 50 })]);
    expect(getCitations("k").map((c) => c.id)).toEqual(["m:e1@0-10", "m:e1@40-50"]);
  });
});
