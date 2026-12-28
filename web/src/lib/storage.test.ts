import { afterEach, describe, expect, it } from "vitest";
import { FORMER_STORAGE_PREFIXES, STORAGE_PREFIX, carryOverBrowserStorage, carryOverStorage } from "./storage";

afterEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe("carryOverStorage", () => {
  it("copies each key under a former prefix to the current one", () => {
    const s = window.localStorage;
    s.setItem("old.theme", "dark");
    s.setItem("old.sidebarWidth", "300");
    s.setItem("other.theme", "light");

    expect(carryOverStorage(s, "new.", ["old."])).toBe(2);
    expect(s.getItem("new.theme")).toBe("dark");
    expect(s.getItem("new.sidebarWidth")).toBe("300");
    expect(s.getItem("new.other")).toBeNull();
    // The former keys stay, so an older version still finds them.
    expect(s.getItem("old.theme")).toBe("dark");
  });

  it("never overwrites a key the current version already wrote", () => {
    const s = window.localStorage;
    s.setItem("old.accent", "teal");
    s.setItem("new.accent", "rose");
    carryOverStorage(s, "new.", ["old."]);
    expect(s.getItem("new.accent")).toBe("rose");
  });

  it("copies once: a key removed later is not brought back", () => {
    const s = window.localStorage;
    s.setItem("old.theme", "dark");
    carryOverStorage(s, "new.", ["old."]);
    s.removeItem("new.theme"); // the theme went back to "system"
    expect(carryOverStorage(s, "new.", ["old."])).toBe(0);
    expect(s.getItem("new.theme")).toBeNull();
  });

  it("works on session storage too", () => {
    const s = window.sessionStorage;
    s.setItem("old.launcherPicks", '["hermes:a"]');
    carryOverStorage(s, "new.", ["old."]);
    expect(s.getItem("new.launcherPicks")).toBe('["hermes:a"]');
  });

  it("skips a former prefix equal to the current one", () => {
    const s = window.localStorage;
    s.setItem("new.theme", "dark");
    expect(carryOverStorage(s, "new.", ["new."])).toBe(0);
    expect(s.length).toBe(1);
  });

  it("does nothing when storage cannot be read", () => {
    const broken = {
      get length(): number {
        throw new Error("blocked");
      },
    } as unknown as Storage;
    expect(carryOverStorage(broken, "new.", ["old."])).toBe(0);
  });

  it("knows the prefix from before the rename", () => {
    expect(FORMER_STORAGE_PREFIXES).toContain("orus."); // rename:keep
    expect(STORAGE_PREFIX.endsWith(".")).toBe(true);
  });
});

describe("carryOverBrowserStorage", () => {
  it("carries local and session storage over with the shipped prefixes", () => {
    const former = FORMER_STORAGE_PREFIXES.find((p) => p !== STORAGE_PREFIX);
    if (!former) return; // before the sweep, the former prefix is the current one
    window.localStorage.setItem(former + "theme", "dark");
    window.sessionStorage.setItem(former + "launcherPicks", "[]");
    carryOverBrowserStorage();
    expect(window.localStorage.getItem(STORAGE_PREFIX + "theme")).toBe("dark");
    expect(window.sessionStorage.getItem(STORAGE_PREFIX + "launcherPicks")).toBe("[]");
  });
});
