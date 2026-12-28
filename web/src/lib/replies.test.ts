import { afterEach, describe, expect, it } from "vitest";
import { clearReplies, getReplyTo, quoteReply, replyExcerpt, restoreReplyTo, setReplyTo, type ReplyTo } from "./replies";

const atlas: ReplyTo = { entryId: "e1", runId: "r1", text: "Three things came in overnight.", author: "Atlas", authorBotKey: "hermes:atlas" };

afterEach(() => clearReplies());

describe("replies", () => {
  it("keeps one reply per draft, and forgets it", () => {
    setReplyTo("hermes:atlas", atlas);
    expect(getReplyTo("hermes:atlas")).toEqual(atlas);
    expect(getReplyTo("hermes:mail")).toBeUndefined();
    setReplyTo("hermes:atlas", undefined);
    expect(getReplyTo("hermes:atlas")).toBeUndefined();
  });

  it("puts a reply back on Undo, unless the draft replies to another message by now", () => {
    restoreReplyTo("hermes:atlas", atlas);
    expect(getReplyTo("hermes:atlas")?.entryId).toBe("e1");
    const other = { ...atlas, entryId: "e2" };
    setReplyTo("hermes:atlas", other);
    restoreReplyTo("hermes:atlas", atlas);
    expect(getReplyTo("hermes:atlas")?.entryId).toBe("e2");
    restoreReplyTo("hermes:mail", undefined);
    expect(getReplyTo("hermes:mail")).toBeUndefined();
  });

  it("quotes the message with who wrote it, then your words", () => {
    expect(quoteReply(atlas, "Do the second one first")).toBe("Atlas wrote:\n> Three things came in overnight.\n\nDo the second one first");
    expect(quoteReply({ ...atlas, author: " " }, "ok")).toBe("> Three things came in overnight.\n\nok");
  });

  it("quotes a message you sent as yours (DECISIONS 194)", () => {
    expect(quoteReply({ ...atlas, author: "you", authorBotKey: undefined, mine: true }, "Shorter")).toBe("You wrote:\n> Three things came in overnight.\n\nShorter");
  });

  it("quotes only the start of a long message, cut at a word", () => {
    const long = `${"word ".repeat(200)}end`;
    const cut = replyExcerpt(long, 40);
    expect(cut.length).toBeLessThanOrEqual(40);
    expect(cut.endsWith("word…")).toBe(true);
    expect(replyExcerpt("short", 40)).toBe("short");
  });
});
