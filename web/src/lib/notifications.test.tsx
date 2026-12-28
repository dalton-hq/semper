import { afterEach, describe, expect, it, vi } from "vitest";
import { notifyDefault, notifyLine, notifyLive, readNotify, readNotifyEnv, setNotify, showNote } from "./notifications";

const note = { group: "hermes:social", title: "social", body: "Publish the post?", path: "/run/r1" };

afterEach(() => {
  window.localStorage.clear();
  delete window.semperDesktop;
  vi.unstubAllGlobals();
});

describe("the notifications switch", () => {
  it("is on in the desktop app and off in a browser until you turn it on", () => {
    expect(notifyDefault({ desktop: true, permission: "unsupported" })).toBe(true);
    expect(notifyDefault({ desktop: false, permission: "granted" })).toBe(false);
    expect(readNotify({ desktop: false, permission: "granted" })).toBe(false);
    setNotify(true);
    expect(readNotify({ desktop: false, permission: "granted" })).toBe(true);
    setNotify(false);
    expect(readNotify({ desktop: true, permission: "unsupported" })).toBe(false);
  });

  it("shows notifications only when on, and in a browser only with its permission", () => {
    expect(notifyLive(true, { desktop: true, permission: "unsupported" })).toBe(true);
    expect(notifyLive(true, { desktop: false, permission: "granted" })).toBe(true);
    expect(notifyLive(true, { desktop: false, permission: "default" })).toBe(false);
    expect(notifyLive(true, { desktop: false, permission: "denied" })).toBe(false);
    expect(notifyLive(false, { desktop: true, permission: "granted" })).toBe(false);
  });

  it("says what happens, in each case", () => {
    expect(notifyLine(true, { desktop: true, permission: "unsupported" })).toBe(
      "A notification when something new needs you, or a snoozed item comes back, and one more when you did not see a question. At most one per agent every 2 minutes. A click opens it.",
    );
    expect(notifyLine(false, { desktop: true, permission: "unsupported" })).toBe("No notifications. The app's icon and the menu bar still count what needs you.");
    expect(notifyLine(false, { desktop: false, permission: "unsupported" })).toBe("This browser cannot show notifications.");
    expect(notifyLine(true, { desktop: false, permission: "denied" })).toBe("This browser blocks notifications from Semper. Allow them in its site settings, then turn this on.");
    expect(notifyLine(true, { desktop: false, permission: "granted" })).toBe(
      "A notification when something new needs you, or a snoozed item comes back, and one more when you did not see a question, while this tab is open. At most one per agent every 2 minutes.",
    );
    expect(notifyLine(false, { desktop: false, permission: "default" })).toBe("Off. Turn it on for a notification when something new needs you, while this tab is open.");
  });

  it("reads where it runs", () => {
    expect(readNotifyEnv()).toEqual({ desktop: false, permission: "unsupported" });
    vi.stubGlobal("Notification", { permission: "denied" });
    expect(readNotifyEnv()).toEqual({ desktop: false, permission: "denied" });
    window.semperDesktop = { notify: vi.fn(), onOpen: vi.fn(() => () => {}) };
    expect(readNotifyEnv().desktop).toBe(true);
  });
});

describe("showNote", () => {
  it("hands the note to the desktop app when the page runs in it", () => {
    const notify = vi.fn();
    window.semperDesktop = { notify, onOpen: vi.fn(() => () => {}) };
    showNote({ ...note, ids: ["a1"] }, () => {});
    expect(notify).toHaveBeenCalledWith(note);
  });

  it("shows a browser notification otherwise, and a click opens the page", () => {
    const made: { title: string; opts: NotificationOptions; onclick: (() => void) | null; close: () => void }[] = [];
    class FakeNotification {
      static permission = "granted";
      onclick: (() => void) | null = null;
      close = vi.fn();
      constructor(
        public title: string,
        public opts: NotificationOptions,
      ) {
        made.push(this);
      }
    }
    vi.stubGlobal("Notification", FakeNotification);
    const open = vi.fn();
    showNote({ ...note, ids: ["a1"] }, open);
    expect(made[0]?.title).toBe("social");
    expect(made[0]?.opts).toMatchObject({ body: "Publish the post?", tag: "hermes:social" });
    made[0]?.onclick?.();
    expect(open).toHaveBeenCalledWith("/run/r1");
    expect(made[0]?.close).toHaveBeenCalled();
  });

  it("shows nothing in a browser without permission", () => {
    const ctor = vi.fn();
    vi.stubGlobal("Notification", Object.assign(ctor, { permission: "default" }));
    showNote({ ...note, ids: ["a1"] }, () => {});
    expect(ctor).not.toHaveBeenCalled();
  });
});
