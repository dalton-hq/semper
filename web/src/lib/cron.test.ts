import { describe, expect, it } from "vitest";
import { checkDeadline, cronFromPreset, nextDue, parseCron, presetFromCron, previewSchedule, slugFromName, type Preset } from "./cron";

const iso = (d: Date[]) => d.map((x) => x.toISOString().replace(".000Z", "Z"));

function next(expr: string, zone: string, from: string, n: number): string[] {
  const parsed = parseCron(expr);
  if (!parsed.schedule) throw new Error(parsed.error);
  return iso(nextDue(parsed.schedule, new Date(from), zone, n));
}

describe("parseCron", () => {
  it("refuses bad schedules in one sentence, like the daemon", () => {
    for (const [expr, word] of [
      ["0 10 * *", "5 fields"],
      ["60 10 * * *", "minute"],
      ["0 24 * * *", "hour"],
      ["0 10 * * 8", "day of week"],
      ["*/0 * * * *", "step"],
      ["5-1 * * * *", "minute"],
    ] as const) {
      const r = parseCron(expr);
      expect(r.schedule).toBeUndefined();
      expect(r.error).toContain(word);
      expect(r.error?.endsWith(".")).toBe(true);
    }
  });

  it("takes lists, ranges, steps and names", () => {
    for (const expr of ["30 8 * * 1-5", "0 9 * * MON", "*/15 * * * *", "0 9-17/2 * * *", "0 0 1 jan *", "0 12 * * 7"]) {
      expect(parseCron(expr).error).toBeUndefined();
    }
  });
});

describe("nextDue", () => {
  it("counts weekdays and Sunday as 0 or 7", () => {
    expect(next("30 8 * * 1-5", "UTC", "2026-11-13T09:00:00Z", 2)).toEqual(["2026-11-16T08:30:00Z", "2026-11-17T08:30:00Z"]);
    expect(next("0 12 * * 7", "UTC", "2026-11-13T00:00:00Z", 1)).toEqual(["2026-11-15T12:00:00Z"]);
  });

  it("keeps the local time across DST in New York, skips 02:30 when it does not exist, and counts 01:30 once", () => {
    expect(next("0 9 * * *", "America/New_York", "2026-03-07T00:00:00Z", 3)).toEqual([
      "2026-03-07T14:00:00Z",
      "2026-03-08T13:00:00Z",
      "2026-03-09T13:00:00Z",
    ]);
    expect(next("30 2 * * *", "America/New_York", "2026-03-07T00:00:00Z", 2)).toEqual(["2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z"]);
    expect(next("30 1 * * *", "America/New_York", "2026-10-31T12:00:00Z", 2)).toEqual(["2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"]);
  });

  it("does the same in Jerusalem", () => {
    expect(next("0 10 * * *", "Asia/Jerusalem", "2026-03-26T00:00:00Z", 3)).toEqual([
      "2026-03-26T08:00:00Z",
      "2026-03-27T07:00:00Z",
      "2026-03-28T07:00:00Z",
    ]);
    expect(next("30 1 * * *", "Asia/Jerusalem", "2026-10-24T12:00:00Z", 2)).toEqual(["2026-10-24T22:30:00Z", "2026-10-25T23:30:00Z"]);
  });
});

describe("presets", () => {
  it("turn into cron and back", () => {
    const cases: [Preset, string][] = [
      [{ kind: "daily", time: "10:00", day: 1, cron: "" }, "0 10 * * *"],
      [{ kind: "weekdays", time: "08:30", day: 1, cron: "" }, "30 8 * * 1-5"],
      [{ kind: "weekly", time: "17:00", day: 5, cron: "" }, "0 17 * * 5"],
      [{ kind: "cron", time: "09:00", day: 1, cron: "0 9 1 * *" }, "0 9 1 * *"],
    ];
    for (const [preset, cron] of cases) {
      expect(cronFromPreset(preset)).toBe(cron);
      const back = presetFromCron(cron);
      expect(back.kind).toBe(preset.kind);
      expect(cronFromPreset(back)).toBe(cron);
    }
    expect(presetFromCron("0 9 * * 7")).toMatchObject({ kind: "weekly", day: 0, time: "09:00" });
    expect(presetFromCron("*/30 * * * *").kind).toBe("cron");
  });
});

describe("slugFromName", () => {
  it("makes an id the daemon takes", () => {
    expect(slugFromName("Daily post drafted")).toBe("daily-post-drafted");
    expect(slugFromName("  Team notes in Slack! ")).toBe("team-notes-in-slack");
    expect(slugFromName("Café 9:00 check")).toBe("caf-9-00-check");
    expect(slugFromName("null")).toBe("null-deadline");
    expect(slugFromName("!!!")).toBe("");
    expect(slugFromName("ab ".repeat(30))).toBe("ab-".repeat(16).slice(0, -1));
  });
});

describe("previewSchedule and checkDeadline", () => {
  const now = new Date("2026-11-13T09:00:00Z");

  it("preview the next five, or say why not", () => {
    const ok = previewSchedule("0 17 * * fri", "Europe/London", now);
    expect(ok.error).toBe("");
    expect(ok.description).toBe("Every Friday by 17:00");
    expect(iso(ok.nextDue)[0]).toBe("2026-11-13T17:00:00Z");
    expect(ok.nextDue).toHaveLength(5);
    for (const [cron, zone] of [
      ["0 25 * * *", "UTC"],
      ["0 9 * * *", "Nowhere/Land"],
      ["0 0 30 2 *", "UTC"],
      ["*/10 * * * *", "UTC"],
    ] as const) {
      const bad = previewSchedule(cron, zone, now);
      expect(bad.error).not.toBe("");
      expect(bad.nextDue).toHaveLength(0);
    }
  });

  it("check a deadline like the daemon", () => {
    const good = { id: "blog-daily", name: "Daily post", schedule: "0 10 * * *", timeZone: "UTC", graceMs: 15 * 60_000, lookbackMs: 12 * 3_600_000 };
    expect(checkDeadline(good, now)).toBe("");
    expect(checkDeadline({ ...good, id: "null" }, now)).toContain('"null"');
    expect(checkDeadline({ ...good, id: "Blog" }, now)).toContain("id");
    expect(checkDeadline({ ...good, name: " " }, now)).toContain("name");
    expect(checkDeadline({ ...good, graceMs: 25 * 3_600_000 }, now)).toContain("Grace");
    expect(checkDeadline({ ...good, schedule: "0 * * * *", graceMs: 3_600_000 }, now)).toContain("between due times");
    expect(checkDeadline({ ...good, lookbackMs: 0 }, now)).toContain("Lookback");
  });
});
