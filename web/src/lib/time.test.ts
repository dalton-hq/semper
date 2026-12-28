import { describe, expect, it } from "vitest";
import { ago, clock, dayClock, dayWords, duration, inFuture, sameDay, shortWhen } from "./time";
import { today, yesterday } from "../test/build";

const now = today(9, 4);

describe("clock", () => {
  it("writes 24 hour time with leading zeros", () => {
    expect(clock(today(8, 5))).toBe("08:05");
    expect(clock(today(18, 4))).toBe("18:04");
  });
});

describe("dayClock", () => {
  it("names the day only when it is not today", () => {
    expect(dayClock(today(8, 12), now)).toBe("08:12");
    expect(dayClock(yesterday(18, 4), now)).toBe("18:04 yesterday");
    expect(dayClock(new Date(2026, 10, 14, 9, 11), now)).toBe("09:11 tomorrow");
    expect(dayClock(new Date(2026, 10, 10, 18, 4), now)).toBe("Tue 18:04");
    expect(dayClock(new Date(2026, 10, 2, 7, 0), now)).toBe("2 Nov 07:00");
  });
});

describe("ago", () => {
  it("is relative under one hour, then clock time", () => {
    expect(ago(new Date(now.getTime() - 4_000), now)).toBe("4 s ago");
    expect(ago(new Date(now.getTime() - 18 * 60_000), now)).toBe("18 min ago");
    expect(ago(today(8, 0), now)).toBe("08:00");
    expect(ago(yesterday(23, 30), now)).toBe("23:30 yesterday");
  });
});

describe("inFuture", () => {
  it("is relative under one hour, then clock time", () => {
    expect(inFuture(today(9, 11), now)).toBe("in 7 min");
    expect(inFuture(today(11, 0), now)).toBe("11:00");
  });
});

describe("duration", () => {
  it("says minutes and hours in plain words", () => {
    expect(duration(20_000)).toBe("under 1 min");
    expect(duration(7 * 60_000)).toBe("7 min");
    expect(duration(60 * 60_000)).toBe("1 h");
    expect(duration(65 * 60_000)).toBe("1 h 5 min");
  });
});

describe("shortWhen", () => {
  it("fits in the rail", () => {
    expect(shortWhen(new Date(now.getTime() - 20_000), now)).toBe("just now");
    expect(shortWhen(new Date(now.getTime() - 18 * 60_000), now)).toBe("18 min");
    expect(shortWhen(today(2, 43), now)).toBe("02:43");
    expect(shortWhen(yesterday(18, 4), now)).toBe("yesterday");
    expect(shortWhen(new Date(2026, 10, 10, 18, 4), now)).toBe("Tue");
    expect(shortWhen(new Date(2026, 10, 2, 7, 0), now)).toBe("2 Nov");
  });
});

describe("dayWords", () => {
  it("names the day of a stretch of the thread", () => {
    expect(dayWords(today(2, 0), now)).toBe("Today");
    expect(dayWords(yesterday(23, 0), now)).toBe("Yesterday");
    expect(dayWords(new Date(2026, 10, 10, 8, 0), now)).toBe("Tue 10 Nov");
    expect(sameDay(today(0, 1), today(23, 59))).toBe(true);
    expect(sameDay(yesterday(23, 59), today(0, 1))).toBe(false);
  });
});
