import { describe, expect, it } from "vitest";
import { bot } from "../test/build";
import { membersOf } from "./members";

describe("membersOf", () => {
  it("gives a group's members from the roster, in the group's order, and none for a bot", () => {
    const [a, b] = [bot("a"), bot("b")];
    const team = bot("team", undefined, { isGroup: true, memberBotKeys: [b.botKey, "hermes:gone", a.botKey] });
    expect(membersOf(team, [a, b, team]).map((m) => m.name)).toEqual(["b", "a"]);
    expect(membersOf(a, [a, b, team])).toEqual([]);
  });
});
