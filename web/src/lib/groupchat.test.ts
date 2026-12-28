import { describe, expect, it } from "vitest";
import { authorOf, authorShown, fromAgent, groupChatAbout } from "./groupchat";
import { MessageRole, bot, message, today } from "../test/build";

const from = (entryId: string, author: string, extra: Parameters<typeof message>[5] = {}) =>
  message("r", entryId, MessageRole.BOT, `${author} says`, today(8, 0), { author, authorBotKey: author ? `hermes:${author}` : "", ...extra });

describe("fromAgent", () => {
  it("is a prompt another agent wrote, not one from you (DECISIONS 192)", () => {
    const peer = { author: "Mail sorter", authorBotKey: "hermes:demo-sorter" };
    expect(fromAgent(message("r", "u1", MessageRole.USER, "done", today(8, 0), peer))).toBe(true);
    expect(fromAgent(message("r", "u2", MessageRole.USER, "done", today(8, 0)))).toBe(false);
    expect(fromAgent(message("r", "b1", MessageRole.BOT, "done", today(8, 0), peer))).toBe(false);
  });
});

describe("authorShown", () => {
  it("names another agent's message to this one, and does not count it as yours (DECISIONS 192)", () => {
    const msgs = [
      message("r", "u1", MessageRole.USER, "Mail sorter: done", today(8, 0), { author: "Mail sorter", authorBotKey: "hermes:demo-sorter" }),
      from("b1", "blog"),
      from("b2", "blog"),
    ];
    expect([...authorShown(msgs)]).toEqual(["u1", "b1"]);
  });

  it("names a member once at the start of each turn of theirs, like a chat app", () => {
    const msgs = [
      message("r", "u1", MessageRole.USER, "Who takes the post?", today(8, 0)),
      from("b1", "blog"),
      from("b2", "blog"),
      from("s1", "social"),
      from("b3", "blog"),
    ];
    expect([...authorShown(msgs)]).toEqual(["b1", "s1", "b3"]);
  });

  it("names the member again after you write, even when the same one answers", () => {
    const msgs = [from("b1", "blog"), message("r", "u1", MessageRole.USER, "and then?", today(8, 1)), from("b2", "blog")];
    expect([...authorShown(msgs)]).toEqual(["b1", "b2"]);
  });

  it("does not let notes and empty entries break a turn, and names an ask", () => {
    const msgs = [
      from("b1", "blog"),
      message("r", "n1", MessageRole.SYSTEM, "Used github_open_pr", today(8, 1), { author: "blog", authorBotKey: "hermes:blog" }),
      from("e1", "blog", { text: "" }),
      from("b2", "blog"),
      message("r", "a1", MessageRole.APPROVAL, "Publish it?", today(8, 2), { author: "social", authorBotKey: "hermes:social" }),
    ];
    expect([...authorShown(msgs)]).toEqual(["b1", "a1"]);
  });

  it("tells members apart by their agent, and by name when the provider gives no id", () => {
    const msgs = [
      from("b1", "blog"),
      from("b2", "blog", { authorBotKey: "hermes:blog-2" }),
      message("r", "p1", MessageRole.BOT, "hi", today(8, 3), { author: "Dana" }),
      message("r", "p2", MessageRole.BOT, "again", today(8, 4), { author: "Dana" }),
    ];
    expect([...authorShown(msgs)]).toEqual(["b1", "b2", "p1"]);
  });

  it("names nobody in a chat with one agent", () => {
    const msgs = [message("r", "u1", MessageRole.USER, "hi", today(8, 0)), message("r", "b1", MessageRole.BOT, "hello", today(8, 1))];
    expect(authorShown(msgs).size).toBe(0);
  });
});

describe("authorOf", () => {
  const roster = [bot("Triage", undefined, { botKey: "hermes:triage" }), bot("old", undefined, { gone: true })];

  it("uses the agent's name in Semper, and says the name it wrote under when it was renamed since", () => {
    const m = from("f1", "scout", { authorBotKey: "hermes:triage" });
    const a = authorOf(m, roster)!;
    expect(a.name).toBe("Triage");
    expect(a.wroteAs).toBe("scout");
    expect(a.bot?.botKey).toBe("hermes:triage");
    expect(a.linked).toBe(true);
  });

  it("says nothing more when the names match", () => {
    expect(authorOf(from("a1", "Triage", { authorBotKey: "hermes:triage" }), roster)?.wroteAs).toBe("");
  });

  it("keeps the agent of a member gone from the provider, for its mark, without a link", () => {
    const a = authorOf(from("o1", "old"), roster)!;
    expect(a.name).toBe("old");
    expect(a.bot?.name).toBe("old");
    expect(a.linked).toBe(false);
  });

  it("shows the name the message carries for a member Semper does not list", () => {
    const a = authorOf(message("r", "p1", MessageRole.BOT, "hi", today(8, 0), { author: "Dana" }), roster)!;
    expect(a).toEqual({ name: "Dana", bot: undefined, wroteAs: "", linked: false });
  });

  it("is undefined for a message with no author", () => {
    expect(authorOf(message("r", "b1", MessageRole.BOT, "hello", today(8, 0)), roster)).toBeUndefined();
  });
});

describe("groupChatAbout", () => {
  it("names the members, and counts the ones Semper does not list", () => {
    const [a, b, c] = [bot("blog"), bot("social"), bot("research")];
    expect(groupChatAbout([a!, b!], 2)).toBe("A group chat of blog and social.");
    expect(groupChatAbout([a!, b!, c!], 3)).toBe("A group chat of blog, social and research.");
    expect(groupChatAbout([a!], 3)).toBe("A group chat of blog and 2 more.");
    expect(groupChatAbout([], 0)).toBe("A group chat.");
  });
});
