import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { BotSchema, UpdateKind, UpdateSchema } from "../gen/semper/v1/semper_pb";
import { agentUpdateWords, compareVersions, namesList, newestSeq, scheduleWords, updateAgentName, updatesByDay, versionWords } from "./updates";

const upd = (init: MessageInitShape<typeof UpdateSchema>) => create(UpdateSchema, { provider: "hermes", botKey: "hermes:blog", ...init });
const names: Record<string, string> = { "hermes:blog": "blog", "hermes:social": "social", "hermes:ops": "ops" };
const nameOf = (k: string) => names[k] ?? k;

describe("agentUpdateWords", () => {
  it.each([
    [{ kind: UpdateKind.ADDED, to: "blog" }, "New in Hermes.", undefined],
    [{ kind: UpdateKind.RENAMED, from: "brief", to: "blog" }, "Renamed from brief.", undefined],
    [{ kind: UpdateKind.TITLE, from: "blog", to: "Blog writer" }, 'Its title is now "Blog writer".', 'It was "blog".'],
    [{ kind: UpdateKind.DESCRIPTION, from: "Drafts posts.", to: "Drafts posts and opens PRs." }, "Its description changed.", "Drafts posts and opens PRs."],
    [{ kind: UpdateKind.DESCRIPTION, from: "Drafts posts." }, "Its description was removed.", "It was: Drafts posts."],
    [{ kind: UpdateKind.LOOK, from: "blob blue", to: "hex red" }, "Has a new look in Hermes.", undefined],
    [{ kind: UpdateKind.HIDDEN }, "Hidden in Hermes. Semper still reads it.", undefined],
    [{ kind: UpdateKind.SHOWN }, "Shown again in Hermes.", undefined],
    [{ kind: UpdateKind.MEMBERS, addedBotKeys: ["hermes:social", "hermes:ops"], removedBotKeys: ["hermes:gone"] }, "social and ops joined. hermes:gone left.", undefined],
    [{ kind: UpdateKind.GONE, from: "blog" }, "Removed from Hermes.", undefined],
    [{ kind: UpdateKind.BACK }, "Back in Hermes.", undefined],
    [{ kind: UpdateKind.ROUTINE_ADDED, subject: "Daily post", to: "CRON_TZ=UTC 0 9 * * *" }, "New routine: Daily post.", "Every day at 09:00 (UTC)."],
    [{ kind: UpdateKind.ROUTINE_REMOVED, subject: "Daily post" }, "Routine removed: Daily post.", undefined],
    [{ kind: UpdateKind.ROUTINE_RENAMED, subject: "Morning post", from: "Daily post", to: "Morning post" }, "Routine Daily post is now Morning post.", undefined],
    [{ kind: UpdateKind.ROUTINE_PAUSED, subject: "CFP inbox watch" }, "CFP inbox watch was turned off.", undefined],
    [{ kind: UpdateKind.ROUTINE_RESUMED, subject: "Weekend digest" }, "Weekend digest was turned on.", undefined],
    [
      { kind: UpdateKind.ROUTINE_SCHEDULE, subject: "Inbox sweep", from: "Every 3 hours", to: "Every 2 hours" },
      "Inbox sweep runs on a new schedule: every 2 hours.",
      "It was every 3 hours.",
    ],
    [
      { kind: UpdateKind.ROUTINE_SCHEDULE, subject: "Weekly brief", from: "Fridays at 16:00", to: "Mondays at 09:00" },
      "Weekly brief runs on a new schedule: Mondays at 09:00.",
      "It was Fridays at 16:00.",
    ],
    [{ kind: UpdateKind.ROUTINE_PROMPT, subject: "Daily post", from: "Write one.", to: "Write two." }, "Daily post has a new prompt.", "Write two."],
    [{ kind: 99 as UpdateKind }, "Its setup changed.", undefined],
  ])("%o", (init, text, detail) => {
    expect(agentUpdateWords(upd(init), nameOf)).toEqual({ text, detail });
  });

  it("names the provider the agent is at", () => {
    expect(agentUpdateWords(upd({ provider: "hermes", kind: UpdateKind.GONE }), nameOf).text).toBe("Removed from Hermes.");
  });

  it("says archived for a Semper bot, which you archive and take back", () => {
    const words = (kind: UpdateKind) => agentUpdateWords(upd({ provider: "semper", kind }), nameOf).text;
    expect([UpdateKind.GONE, UpdateKind.BACK].map(words)).toEqual(["Archived.", "Taken back."]);
  });
});

describe("versionWords", () => {
  it("says the tool updated, went back, or just its version", () => {
    expect(versionWords({ provider: "hermes", from: "1.1.0", to: "1.2.0" })).toEqual({ text: "Hermes updated to 1.2.0.", detail: "It was 1.1.0." });
    expect(versionWords({ provider: "hermes", from: "1.10.0", to: "1.9.2" })).toEqual({ text: "Hermes went back to 1.9.2.", detail: "It was 1.10.0." });
    expect(versionWords({ provider: "hermes", from: "", to: "0.21.1" })).toEqual({ text: "Hermes 0.21.1." });
  });
});

describe("helpers", () => {
  it("compares versions by their numbers", () => {
    expect(compareVersions("1.10.0", "1.9.9")).toBeGreaterThan(0);
    expect(compareVersions("1.2.0", "1.2")).toBe(0);
    expect(compareVersions("0.21.1", "0.21.2")).toBeLessThan(0);
  });

  it("says a schedule as the routine's Details does", () => {
    expect(scheduleWords("CRON_TZ=Asia/Jerusalem 0 9 * * 1-5")).toBe("Every weekday at 09:00 (Asia/Jerusalem)");
    expect(scheduleWords("0 9 * * *")).toBe("Every day at 09:00");
    expect(scheduleWords("Sun–Thu around 8:44 AM")).toBe("Sun–Thu around 8:44 AM");
  });

  it("lists names in a sentence", () => {
    expect(namesList([])).toBe("");
    expect(namesList(["blog"])).toBe("blog");
    expect(namesList(["blog", "social", "ops"])).toBe("blog, social and ops");
  });

  it("names the agent by the bot, else by what the update kept", () => {
    expect(updateAgentName(upd({ kind: UpdateKind.RENAMED }), create(BotSchema, { name: "writer" }))).toBe("writer");
    expect(updateAgentName(upd({ kind: UpdateKind.GONE, from: "digest", botKey: "hermes:demo-digest" }), undefined)).toBe("digest");
    expect(updateAgentName(upd({ kind: UpdateKind.HIDDEN, botKey: "hermes:demo-x" }), undefined)).toBe("demo-x");
  });

  it("groups by day, newest first, and finds the newest seq", () => {
    const now = new Date(2026, 10, 16, 15, 0);
    const at = (h: number) => timestampFromDate(new Date(now.getTime() - h * 3_600_000));
    const list = [upd({ seq: 9n, at: at(1) }), upd({ seq: 8n, at: at(2) }), upd({ seq: 5n, at: at(26) }), upd({ seq: 2n, at: at(80) })];
    const days = updatesByDay(list, now);
    expect(days.map((d) => [d.day, d.updates.length])).toEqual([
      ["Today", 2],
      ["Yesterday", 1],
      [expect.stringMatching(/^\w{3} \d+ \w{3}$/), 1],
    ]);
    expect(newestSeq(list)).toBe(9n);
    expect(newestSeq([])).toBe(0n);
  });
});
