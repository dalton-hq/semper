import { describe, expect, it } from "vitest";
import { scheduleInWords } from "./schedule";

describe("scheduleInWords", () => {
  it("reads the presets in plain words", () => {
    expect(scheduleInWords("30 8 * * 1-5")).toBe("Every weekday by 08:30");
    expect(scheduleInWords("0 10 * * *")).toBe("Every day by 10:00");
    expect(scheduleInWords("15 * * * *")).toBe("Every hour, at 15 past");
    expect(scheduleInWords("0 */2 * * *")).toBe("Every 2 hours");
    expect(scheduleInWords("0 17 * * 5")).toBe("Every Friday by 17:00");
    expect(scheduleInWords("0 9 * * 7")).toBe("Every Sunday by 09:00");
    expect(scheduleInWords("0 9 * * mon")).toBe("Every Monday by 09:00");
  });

  it("keeps anything else as the raw schedule", () => {
    expect(scheduleInWords("0 9 1 * *")).toBe("0 9 1 * *");
    expect(scheduleInWords("0 9 * * 1,3,5")).toBe("0 9 * * 1,3,5");
    expect(scheduleInWords("nonsense")).toBe("nonsense");
  });
});
