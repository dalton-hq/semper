import { describe, expect, it } from "vitest";
import { group, note, NoteDeliveryState, NoteScope, today, ts } from "../test/build";
import {
  addsWords,
  noteActive,
  noteHad,
  noteLine,
  noteReaches,
  noteSize,
  notesFor,
  notesTotal,
  onTheWayKey,
  plusWords,
  reachOf,
  reachSummary,
  scopeWords,
  withNotes,
} from "./notes";

const now = today(10, 0);
const groups = [group("grp_launch", "Launch team", ["blog", "social"])];
const names = new Map([
  ["hermes:blog", "blog"],
  ["hermes:social", "social"],
  ["hermes:triage", "triage"],
]);

describe("who a note goes to", () => {
  const all = note("note_all", "Freeze deploys until Monday.", today(8, 0));
  const team = note("note_team", "The launch moved to 21 Nov.", today(9, 0), { scope: NoteScope.GROUP, groupId: "grp_launch" });
  const two = note("note_two", "Answer in one paragraph.", today(9, 30), { scope: NoteScope.AGENTS, botKeys: ["hermes:blog", "hermes:triage"] });

  it("reaches everyone, a group's members, or the agents picked", () => {
    expect(noteReaches(all, "hermes:anyone", groups)).toBe(true);
    expect(noteReaches(team, "hermes:social", groups)).toBe(true);
    expect(noteReaches(team, "hermes:triage", groups)).toBe(false);
    expect(noteReaches(note("x", "x", now, { scope: NoteScope.GROUP, groupId: "grp_none" }), "hermes:blog", groups)).toBe(false);
    expect(noteReaches(two, "hermes:triage", groups)).toBe(true);
    expect(noteReaches(two, "hermes:social", groups)).toBe(false);
  });

  it("is had once a send carries it, unless that send was refused or unclear", () => {
    const at = today(9, 50);
    expect(noteHad(note("n", "x", now, { deliveries: [["blog", NoteDeliveryState.DELIVERED, at]] }), "hermes:blog")).toBe(true);
    expect(noteHad(note("n", "x", now, { deliveries: [["blog", NoteDeliveryState.QUEUED, at]] }), "hermes:blog")).toBe(true);
    expect(noteHad(note("n", "x", now, { deliveries: [["blog", NoteDeliveryState.REJECTED, at]] }), "hermes:blog")).toBe(false);
    expect(noteHad(note("n", "x", now, { deliveries: [["blog", NoteDeliveryState.UNKNOWN, at]] }), "hermes:blog")).toBe(false);
    expect(noteHad(note("n", "x", now, { deliveries: [["social", NoteDeliveryState.DELIVERED, at]] }), "hermes:blog")).toBe(false);
  });

  it("lists the notes an agent has not had, newest first, leaving out removed, ended and on their way", () => {
    const had = note("note_had", "Old news.", today(7, 0), { deliveries: [["blog", NoteDeliveryState.DELIVERED, today(7, 30)]] });
    const removed = note("note_removed", "Gone.", today(7, 0), { removedAt: ts(today(7, 10)) });
    const ended = note("note_ended", "Over.", today(7, 0), { until: ts(today(9, 59)) });
    const notes = [all, team, two, had, removed, ended];
    expect(notesFor(notes, "hermes:blog", groups, now).map((n) => n.id)).toEqual(["note_two", "note_team", "note_all"]);
    expect(notesFor(notes, "hermes:triage", groups, now).map((n) => n.id)).toEqual(["note_two", "note_all", "note_had"]);
    const sending = new Set([onTheWayKey("note_all", "hermes:blog")]);
    expect(notesFor(notes, "hermes:blog", groups, now, sending).map((n) => n.id)).toEqual(["note_two", "note_team"]);
    expect(noteActive(ended, now)).toBe(false);
    expect(noteActive(note("x", "x", now, { until: ts(today(11, 0)) }), now)).toBe(true);
  });
});

describe("the text that goes", () => {
  it("puts each note on its own line above the message, newest first", () => {
    const a = note("a", "Freeze deploys until Monday.", new Date(2026, 10, 14, 9, 0));
    const b = note("b", "The launch moved to 21 Nov.", new Date(2026, 10, 12, 9, 0));
    expect(noteLine(a)).toBe("Note pinned in Semper on 14 Nov: Freeze deploys until Monday.");
    expect(withNotes([a, b], "Draft the changelog.")).toBe(
      "Note pinned in Semper on 14 Nov: Freeze deploys until Monday.\nNote pinned in Semper on 12 Nov: The launch moved to 21 Nov.\n\nDraft the changelog.",
    );
    expect(withNotes([], "Draft the changelog.")).toBe("Draft the changelog.");
  });

  it("says how many notes go, and their size", () => {
    expect(addsWords(1)).toBe("Adds 1 note");
    expect(addsWords(2)).toBe("Adds 2 notes");
    expect(plusWords(1)).toBe("plus 1 note");
    expect(plusWords(3)).toBe("plus 3 notes");
    expect(noteSize(note("a", "Freeze deploys until Monday.", now, { approxTokens: 7 }))).toBe("about 7 tokens");
    expect(noteSize(note("a", "Hi", now, { approxTokens: 1 }))).toBe("about 1 token");
    expect(notesTotal([note("a", "x".repeat(40), now, { approxTokens: 10 }), note("b", "y".repeat(20), now, { approxTokens: 5 })])).toBe(
      "2 notes, about 15 tokens in all. At most 10 notes and 4,000 characters.",
    );
  });
});

describe("words for the notes list", () => {
  it("says who a note is for", () => {
    expect(scopeWords(note("a", "x", now), names, groups)).toBe("For everyone");
    expect(scopeWords(note("a", "x", now, { scope: NoteScope.GROUP, groupId: "grp_launch" }), names, groups)).toBe("For Launch team");
    expect(scopeWords(note("a", "x", now, { scope: NoteScope.GROUP, groupId: "grp_gone" }), names, groups)).toBe("For a group Semper no longer has");
    expect(scopeWords(note("a", "x", now, { scope: NoteScope.AGENTS, botKeys: ["hermes:blog", "hermes:triage"] }), names, groups)).toBe("For blog and triage");
  });

  it("says, for each agent in its scope, whether it went and when", () => {
    const n = note("a", "Freeze deploys.", today(8, 0), {
      deliveries: [
        ["blog", NoteDeliveryState.DELIVERED, today(9, 2)],
        ["social", NoteDeliveryState.QUEUED, today(9, 58)],
        ["triage", NoteDeliveryState.REJECTED, today(9, 10)],
        ["muninn", NoteDeliveryState.UNKNOWN, today(9, 20)],
      ],
    });
    const keys = ["hermes:blog", "hermes:social", "hermes:triage", "hermes:muninn", "hermes:research"];
    expect(reachOf(n, keys, now).map((r) => [r.botKey, r.words])).toEqual([
      ["hermes:blog", "Sent with your message at 09:02."],
      ["hermes:social", "On its way with your message."],
      ["hermes:triage", "Your message did not go. It goes with the next one."],
      ["hermes:muninn", "Semper cannot tell if your message arrived. It goes with the next one."],
      ["hermes:research", "Not sent yet. It goes with your next message to it."],
    ]);
    expect(reachSummary(n, keys, now)).toBe("Sent to 1 of 5. 4 wait for your next message to them.");
    expect(reachSummary(note("b", "x", now), ["hermes:blog", "hermes:social"], now)).toBe("Not sent yet. Each agent gets it with your next message to it.");
    expect(reachSummary(note("c", "x", now, { deliveries: [["blog", NoteDeliveryState.DELIVERED, now]] }), ["hermes:blog"], now)).toBe("Sent.");
    const both = note("d", "x", now, { deliveries: [["blog", NoteDeliveryState.DELIVERED, now], ["social", NoteDeliveryState.DELIVERED, now]] });
    expect(reachSummary(both, ["hermes:blog", "hermes:social"], now)).toBe("Sent to all 2.");
    expect(reachSummary(note("e", "x", now), [], now)).toBe("No agent is in its scope now.");
  });
});
