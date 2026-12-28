import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";
import { RunStarterSchema } from "../gen/semper/v1/semper_pb";
import { MessageRole, message, run, today } from "../test/build";
import { fromSchedule, viaShown, viaWords } from "./via";

describe("viaWords", () => {
  it("names the surfaces people know", () => {
    expect(viaWords("telegram")).toBe("via Telegram");
    expect(viaWords("cli")).toBe("via CLI");
    expect(viaWords("cron")).toBe("via cron");
    expect(viaWords("api_server")).toBe("via API");
    expect(viaWords("whatsapp")).toBe("via WhatsApp");
  });

  it("keeps an unknown surface in plain words, and says nothing for none", () => {
    expect(viaWords("bot_room")).toBe("via bot room");
    expect(viaWords("  ")).toBe("");
    expect(viaWords("")).toBe("");
  });
});

describe("viaShown", () => {
  it("labels a run's first message from a surface, not every reply after it", () => {
    const msgs = [
      message("r", "m1", MessageRole.USER, "morning", today(8, 0), { via: "telegram" }),
      message("r", "m2", MessageRole.SYSTEM, "Used calendar_list", today(8, 1), { via: "telegram" }),
      message("r", "m3", MessageRole.BOT, "Two meetings.", today(8, 2), { via: "telegram" }),
      message("r", "m4", MessageRole.USER, "and tomorrow?", today(8, 3), { via: "cli" }),
      message("r", "m5", MessageRole.USER, "from Semper", today(8, 4)),
      message("r", "m6", MessageRole.BOT, "Nothing.", today(8, 5), { via: "cli" }),
    ];
    expect([...viaShown(msgs)]).toEqual(["m1", "m4", "m6"]);
  });

  it("skips notes, so a run that starts with one still labels its first message", () => {
    const msgs = [
      message("r", "n1", MessageRole.SYSTEM, "System prompt", today(7, 0), { via: "cron" }),
      message("r", "m1", MessageRole.USER, "Write the daily report.", today(7, 0), { via: "cron" }),
    ];
    expect([...viaShown(msgs)]).toEqual(["m1"]);
  });
});

describe("fromSchedule (DECISIONS 322)", () => {
  const job = run("a", { opened: today(7, 30) });
  job.startedBy = create(RunStarterSchema, { kind: "routine", id: "j1", name: "Morning Brief" });
  const chat = run("a", { opened: today(7, 30) });

  it("is what a cron session was asked, and the first words of a routine's run", () => {
    expect(fromSchedule(message("r", "m1", MessageRole.USER, "Write it.", today(7, 30), { via: "cron" }), chat, false)).toBe(true);
    expect(fromSchedule(message("r", "m1", MessageRole.USER, "Write it.", today(7, 30)), job, true)).toBe(true);
  });

  it("is never what you wrote, a reply, or a hook's words", () => {
    expect(fromSchedule(message("r", "m1", MessageRole.USER, "Hi", today(7, 30), { via: "telegram" }), chat, true)).toBe(false);
    expect(fromSchedule(message("r", "m2", MessageRole.USER, "And tomorrow?", today(7, 40)), job, false)).toBe(false);
    expect(fromSchedule(message("r", "m1", MessageRole.BOT, "Done.", today(7, 40), { via: "cron" }), job, true)).toBe(false);
    expect(fromSchedule(message("r", "m1", MessageRole.USER, "New mail", today(7, 30), { hookId: "h1" }), job, true)).toBe(false);
  });
});
