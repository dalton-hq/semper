import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { ApprovalCardSchema, RunTrigger } from "../gen/semper/v1/semper_pb";
import { buildThread, checkinWords, firstLine, isInferred, isQuiet, readsAsChat, runStateWords, triggerWords, underHead, type ThreadItem } from "./thread";
import { DutyWindowState, MessageRole, RunSource, RunState, duty, message, run, today, windowAt, yesterday } from "../test/build";

function keys(items: ThreadItem[]): string[] {
  return items.map((i) => i.key);
}

describe("a report's own message (DECISIONS 331)", () => {
  const words = "Sent the morning brief. Two tasks wait for you.";
  const r = run("blog", { id: "a", opened: today(8, 0), closed: today(8, 5), summary: words });
  const under = (text: string, role = MessageRole.BOT, reported = true) => underHead(message("a", "a1", role, text, today(8, 5)), r, reported);

  it("is said by the run's head, word for word, and only for an agent that reports to Semper", () => {
    expect(under(words)).toBe("");
    expect(under(` ${words}\n`)).toBe("");
    expect(under(words, MessageRole.BOT, false)).toBeUndefined();
    expect(under(words, MessageRole.USER)).toBeUndefined();
    expect(under(`${words} And one more thing.`)).toBeUndefined();
  });

  it("finds the line under its marks: the head reads it as plain text", () => {
    const m = message("a", "a1", MessageRole.BOT, `**Sent** the morning brief. Two tasks wait for you.\n\n- one`, today(8, 5));
    expect(underHead(m, r, true)).toBe("- one");
  });

  it("does not say a script's last line again under a head that says it", () => {
    const m = (text: string) => message("a", "a1", MessageRole.BOT, text, today(8, 5));
    const printed = `Photos: 185 new\n\nNotes: 55 new\n${words}\n`;
    expect(underHead(m(printed), r, true, true)).toBe("Photos: 185 new\n\nNotes: 55 new");
    expect(underHead(m(`${words}\n\n${printed}`), r, true, true)).toBe("Photos: 185 new\n\nNotes: 55 new");
    expect(underHead(m(words), r, true, true)).toBe("");
    expect(underHead(m(`${printed}and one more thing`), r, true, true)).toBeUndefined();
    // An agent's words show whole: its last line is no output.
    expect(underHead(m(printed), r, true)).toBeUndefined();
  });

  it("says nothing of a run with no summary", () => {
    expect(underHead(message("a", "a1", MessageRole.BOT, "", today(8, 5)), run("blog", { id: "a", opened: today(8, 0), summary: "" }), true)).toBeUndefined();
  });

  it("keeps the fuller account under the line the head says (DECISIONS 335)", () => {
    expect(under(`${words}\n\nI read 14 emails.\n\nTwo need you.`)).toBe("I read 14 emails.\n\nTwo need you.");
  });
});

describe("a check-in's own message (DECISIONS 335)", () => {
  const at = today(8, 0);
  const said = (text: string, reported = true, role = MessageRole.BOT) => checkinWords(message("a", "a1", role, text, at), reported);

  it("is what the agent called the run, and nothing when it called it nothing: the divider says it checked in", () => {
    expect(said("Checked in: Flights")).toBe("Checked in: Flights");
    expect(said("Checked in.")).toBe("");
  });

  it("is nothing when it only says your own words again, or that a script started", () => {
    const m = message("a", "a1", MessageRole.BOT, "Checked in: Find me a flight to…", at);
    expect(checkinWords(m, true, ["Hello", "Find me  a flight\nto Lisbon"])).toBe("");
    expect(checkinWords(m, true, ["Hello"])).toBe(m.text);
    expect(said("Started.")).toBe("");
  });

  it("is only of an agent that reports to Semper", () => {
    expect(said("Checked in: Flights", false)).toBeUndefined();
    expect(said("Checked in: Flights", true, MessageRole.USER)).toBeUndefined();
    expect(said("Checked into the hotel.")).toBeUndefined();
  });
});

describe("a run that reads as a conversation (DECISIONS 335)", () => {
  const r = run("blog", { id: "a", opened: today(8, 0), closed: today(8, 5), summary: "Found three flights." });
  const checkin = message("a", "a1", MessageRole.BOT, "Checked in: Flights", today(8, 0), { asked: "Find me a flight to Lisbon" });
  const plain = message("a", "a1", MessageRole.BOT, "Checked in: Flights", today(8, 0));
  const report = message("a", "a2", MessageRole.BOT, "Found three flights.\n\nThe 08:10 is direct.", today(8, 5));
  const yours = message("a", "u1", MessageRole.USER, "Only direct ones", today(8, 2));

  it("does once somebody asked for something and the report answers it", () => {
    expect(readsAsChat(r, [checkin, report], true)).toBe(true);
    expect(readsAsChat(r, [plain, yours, report], true)).toBe(true);
  });

  it("does not when nobody asked, before the report is in, or when your words came after it", () => {
    expect(readsAsChat(r, [plain, report], true)).toBe(false);
    expect(readsAsChat(r, [checkin], true)).toBe(false);
    expect(readsAsChat(r, [plain, report, yours], true)).toBe(false);
    expect(readsAsChat(r, undefined, true)).toBe(false);
  });

  it("is only for an agent that reports to Semper", () => {
    expect(readsAsChat(r, [checkin, report], false)).toBe(false);
  });
});

describe("buildThread", () => {
  const a = run("blog", { id: "a", opened: yesterday(22, 0), closed: yesterday(22, 5) });
  const b = run("blog", { id: "b", opened: today(2, 0), closed: today(2, 4) });
  const c = run("blog", { id: "c", opened: today(8, 0), state: RunState.WAITING_HUMAN, source: RunSource.INFERRED });

  it("puts runs oldest first, whatever order the pages came in", () => {
    const items = buildThread([c, b, a], new Map(), [], { complete: true });
    expect(keys(items)).toEqual(["run:a", "run:b", "run:c"]);
  });

  it("keeps a run once when two pages overlap", () => {
    const items = buildThread([c, b, b, a], new Map(), [], { complete: true });
    expect(keys(items)).toEqual(["run:a", "run:b", "run:c"]);
  });

  it("groups each run's messages and marks the entry that asks for you", () => {
    const msgs = new Map([
      ["b", [message("b", "b1", MessageRole.BOT, "Done.", today(2, 4))]],
      [
        "c",
        [
          message("c", "c1", MessageRole.BOT, "Drafted the notes.", today(8, 1)),
          message("c", "c2", MessageRole.BOT, "Sign in again, please.", today(8, 2), {
            approval: create(ApprovalCardSchema, { approvalKind: "computer-handoff" }),
          }),
        ],
      ],
    ]);
    const items = buildThread([c, b, a], msgs, [], { complete: true });
    const [first, second, third] = items;
    expect(first?.kind === "run" && first.messages).toBeUndefined();
    expect(second?.kind === "run" && second.messages?.map((m) => m.entryId)).toEqual(["b1"]);
    expect(second?.kind === "run" && second.askEntryId).toBeUndefined();
    expect(third?.kind === "run" && third.askEntryId).toBe("c2");
  });

  it("places missed deadlines between runs by their due time", () => {
    const d = duty("blog", "blog-daily", "Daily post", [
      windowAt(yesterday(8, 0), DutyWindowState.MISSED),
      windowAt(today(1, 0), DutyWindowState.MISSED),
      windowAt(today(6, 0), DutyWindowState.MET),
    ]);
    const items = buildThread([c, b, a], new Map(), [d], { complete: true });
    expect(keys(items)).toEqual([
      `missed:blog-daily:${yesterday(8, 0).getTime()}`,
      "run:a",
      `missed:blog-daily:${today(1, 0).getTime()}`,
      "run:b",
      "run:c",
    ]);
  });

  it("leaves out misses older than the loaded runs while older runs can still load", () => {
    const d = duty("blog", "blog-daily", "Daily post", [
      windowAt(yesterday(8, 0), DutyWindowState.MISSED),
      windowAt(today(1, 0), DutyWindowState.MISSED),
    ]);
    const items = buildThread([c, b, a], new Map(), [d], { complete: false });
    expect(keys(items)).toEqual(["run:a", `missed:blog-daily:${today(1, 0).getTime()}`, "run:b", "run:c"]);
  });

  it("shows every miss when the agent has no runs at all", () => {
    const d = duty("blog", "blog-daily", "Daily post", [windowAt(today(1, 0), DutyWindowState.MISSED)]);
    expect(buildThread([], new Map(), [d], { complete: true })).toHaveLength(1);
  });
});

describe("words", () => {
  it("names who started a run", () => {
    expect(triggerWords(RunTrigger.SCHEDULE)).toBe("Scheduled");
    expect(triggerWords(RunTrigger.EVENT)).toBe("Event");
    expect(triggerWords(RunTrigger.USER)).toBe("You");
    expect(triggerWords(RunTrigger.SEMPER)).toBe("You");
    expect(triggerWords(RunTrigger.BOT)).toBe("Another agent");
    expect(triggerWords(RunTrigger.UNKNOWN)).toBe("Routine or event");
    // An agent that reports to Semper started on its own and said so.
    expect(triggerWords(RunTrigger.UNKNOWN, true)).toBe("Checked in");
    expect(triggerWords(RunTrigger.USER, true)).toBe("You");
  });

  it("says a run's state", () => {
    const opened = today(8, 0);
    expect(runStateWords(run("x", { opened, state: RunState.RUNNING }))).toBe("working");
    expect(runStateWords(run("x", { opened, state: RunState.WAITING_HUMAN }))).toBe("needs you");
    expect(runStateWords(run("x", { opened }))).toBe("reported back");
    expect(runStateWords(run("x", { opened, partial: true }))).toBe("partly done");
    expect(runStateWords(run("x", { opened, state: RunState.FAILED }))).toBe("failed");
    expect(runStateWords(run("x", { opened, state: RunState.SETTLED }))).toBe("ended without a report");
  });

  it("is honest about guessed summaries", () => {
    expect(isInferred(run("x", { opened: today(8, 0), source: RunSource.INFERRED }))).toBe(true);
    expect(isInferred(run("x", { opened: today(8, 0), source: RunSource.RECEIPT }))).toBe(false);
  });

  it("keeps system and unknown entries quiet, never asks", () => {
    expect(isQuiet(message("r", "a", MessageRole.SYSTEM, "Routine edited", today(8, 0)))).toBe(true);
    expect(isQuiet(message("r", "a", MessageRole.OTHER, "{}", today(8, 0)))).toBe(true);
    expect(isQuiet(message("r", "a", MessageRole.BOT, "Hi", today(8, 0)))).toBe(false);
    expect(
      isQuiet(message("r", "a", MessageRole.OTHER, "?", today(8, 0), { approval: create(ApprovalCardSchema, { approvalKind: "x" }) })),
    ).toBe(false);
  });

  it("cuts a collapsed row to its first line", () => {
    expect(firstLine("one\ntwo")).toBe("one");
    expect(firstLine("abcdefghij", 6)).toBe("abcde…");
  });
});
