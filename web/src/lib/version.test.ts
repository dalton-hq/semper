import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { NewReleaseSchema, VersionStatusSchema, type VersionStatus } from "../gen/semper/v1/semper_pb";
import {
  CHECK_APP_NOTE,
  CHECK_NOTE,
  CHECK_OFF_NOTE,
  INSTALL_COMMAND,
  RELEASE_PAGE,
  VERSION_EVERY_MS,
  VERSION_SOON_MS,
  appUpdateWords,
  checkLine,
  checkNote,
  newerRelease,
  sidebarVersion,
  thisVersion,
  versionReadEvery,
} from "./version";

const now = new Date(2026, 11, 15, 9, 0);

type Init = Exclude<MessageInitShape<typeof VersionStatusSchema>, VersionStatus>;

function status(init: Init = {}): VersionStatus {
  return create(VersionStatusSchema, { version: "0.1.0", releaseBuild: true, checkEnabled: true, ...init });
}

const newer = create(NewReleaseSchema, { version: "0.1.1", name: "Calmer Inbox", url: RELEASE_PAGE });

describe("the version in words", () => {
  it("names this Semper", () => {
    expect(thisVersion(status())).toBe("Semper 0.1.0");
    expect(thisVersion(status({ version: "" }))).toBe("Semper dev");
  });

  it("says a newer release with its name and where to get it", () => {
    const n = newerRelease(status({ newer }));
    expect(n).toEqual({ line: "Semper 0.1.1 is out", name: "Calmer Inbox", url: RELEASE_PAGE, update: { link: "Download it from GitHub" } });
  });

  it("says how to update this Semper, by how it got here (DECISIONS 377)", () => {
    const how = (updateCommand: string) => newerRelease(status({ newer, updateCommand }))?.update;
    // The Mac app: the download and the command do the same.
    expect(how(INSTALL_COMMAND)).toEqual({ line: "Or run this in a terminal:", command: INSTALL_COMMAND, link: "Download it from GitHub" });
    // The command, and Homebrew: a download would sit beside what is there.
    for (const command of ["semper update", "brew upgrade --cask semper-app"]) {
      expect(how(command)).toEqual({ line: "To update, run this in a terminal:", command, link: "See it on GitHub" });
    }
    // Windows, a .deb, an AppImage: the download is the way.
    expect(how("")).toEqual({ link: "Download it from GitHub" });
  });

  it("leaves out a name that only repeats the version", () => {
    for (const name of ["", "v0.1.1", "0.1.1"]) {
      expect(newerRelease(status({ newer: { ...newer, name } }))?.name).toBeUndefined();
    }
  });

  it("links only the releases page, whatever the daemon sent", () => {
    expect(newerRelease(status({ newer: { ...newer, url: "https://evil.example.com/semper.dmg" } }))?.url).toBe(RELEASE_PAGE);
  });

  it("says nothing newer while the switch is off, and in a build that never checks", () => {
    expect(newerRelease(status({ newer, checkEnabled: false }))).toBeUndefined();
    expect(newerRelease(status({ newer, whyNot: "A development build does not check for new versions." }))).toBeUndefined();
  });

  it("says when GitHub last said this is the newest", () => {
    const at = (d: Date) => status({ checkedAt: timestampFromDate(d) });
    expect(checkLine(at(new Date(2026, 11, 15, 8, 42)), now)).toBe("This is the newest version. Checked 18 min ago.");
    expect(checkLine(at(new Date(2026, 11, 15, 6, 5)), now)).toBe("This is the newest version. Checked at 06:05.");
    expect(checkLine(at(new Date(2026, 11, 14, 22, 0)), now)).toBe("This is the newest version. Checked at 22:00 yesterday.");
  });

  it("says why it does not check, and nothing else, in a dev build or the demo", () => {
    expect(checkLine(status({ whyNot: "The demo does not check for new versions." }), now)).toBe("The demo does not check for new versions.");
  });

  it("says GitHub has not answered yet, and nothing while off or when a newer one is out", () => {
    expect(checkLine(status(), now)).toBe("GitHub has not answered yet. Semper asks shortly after it starts, then once a day.");
    expect(checkLine(status({ checkEnabled: false }), now)).toBeUndefined();
    expect(checkLine(status({ newer, checkedAt: timestampFromDate(now) }), now)).toBeUndefined();
  });

  it("says what the switch sends", () => {
    expect(checkNote(true)).toBe(CHECK_NOTE);
    expect(CHECK_NOTE).toBe("Once a day, Semper asks GitHub for its newest release. Nothing about you or your agents is sent.");
    expect(checkNote(false)).toBe(CHECK_OFF_NOTE);
  });

  it("gives the sidebar one quiet line only when a newer release is out", () => {
    expect(sidebarVersion(status({ newer }))).toEqual({ line: "Semper 0.1.1 is out", url: RELEASE_PAGE });
    expect(sidebarVersion(status())).toBeUndefined();
    expect(sidebarVersion(undefined)).toBeUndefined();
    expect(sidebarVersion(status({ newer, checkEnabled: false }))).toBeUndefined();
  });

  it("reads again soon only in Settings, while the daemon waits for GitHub's first answer", () => {
    expect(versionReadEvery(status(), true)).toBe(VERSION_SOON_MS);
    expect(versionReadEvery(status(), false)).toBe(VERSION_EVERY_MS);
    expect(versionReadEvery(undefined, true)).toBe(VERSION_EVERY_MS);
    expect(versionReadEvery(status({ checkedAt: timestampFromDate(now) }), true)).toBe(VERSION_EVERY_MS);
    expect(versionReadEvery(status({ checkEnabled: false }), true)).toBe(VERSION_EVERY_MS);
    expect(versionReadEvery(status({ whyNot: "The demo does not check for new versions." }), true)).toBe(VERSION_EVERY_MS);
  });
});

describe("the desktop app updating itself (DECISIONS 406)", () => {
  const out = status({ newer });

  it("says nothing of its own where the app does not update itself, or nothing newer is out", () => {
    expect(appUpdateWords(out, undefined)).toBeUndefined();
    expect(appUpdateWords(status(), { step: "ready", version: "0.1.1" })).toBeUndefined();
    expect(appUpdateWords(status({ newer, checkEnabled: false }), { step: "ready", version: "0.1.1" })).toBeUndefined();
  });

  it("says how far it is, then waits for the click", () => {
    expect(appUpdateWords(out, { step: "idle" })?.line).toBe("Semper 0.1.1 is out. Getting it.");
    expect(appUpdateWords(out, { step: "downloading", version: "0.1.1", part: null })?.line).toBe("Semper 0.1.1 is out. Getting it.");
    expect(appUpdateWords(out, { step: "downloading", version: "0.1.1", part: 0.42 })?.line).toBe("Semper 0.1.1 is out. Getting it: 42%.");
    expect(appUpdateWords(out, { step: "ready", version: "0.1.1" })).toEqual({
      line: "Semper 0.1.1 is ready.",
      note: "Semper closes and opens again on the new version. It takes about ten seconds.",
      action: { does: "restart", label: "Restart to update" },
      byHand: false,
    });
    expect(appUpdateWords(out, { step: "restarting", version: "0.1.1" })).toEqual({ line: "Restarting into Semper 0.1.1.", byHand: false });
  });

  it("a failed one says why, and leaves the ways to do it by hand", () => {
    expect(appUpdateWords(out, { step: "failed", version: "0.1.1", reason: "Semper could not reach GitHub." })).toEqual({
      line: "Semper 0.1.1 is out.",
      note: "This app could not update itself. Semper could not reach GitHub.",
      action: { does: "retry", label: "Try again" },
      byHand: true,
    });
  });

  it("an older Semper from a terminal answers the new app: says so, with what to do", () => {
    const w = appUpdateWords(out, { step: "current", version: "0.1.1" })!;
    expect(w.line).toBe("This app is Semper 0.1.1 already.");
    expect(w.note).toContain("is 0.1.0, started somewhere else on this computer");
    expect(w.action).toBeUndefined();
  });

  it("the sidebar has a row only when there is something to do", () => {
    for (const step of ["idle", "current"] as const) expect(sidebarVersion(out, { step, version: "0.1.1" })).toBeUndefined();
    expect(sidebarVersion(out, { step: "downloading", version: "0.1.1", part: 0.5 })).toBeUndefined();
    expect(sidebarVersion(out, { step: "ready", version: "0.1.1" })).toEqual({ line: "Semper 0.1.1 is ready. Restart to update", restart: true, busy: false });
    expect(sidebarVersion(out, { step: "restarting", version: "0.1.1" })).toEqual({ line: "Restarting into Semper 0.1.1", restart: true, busy: true });
    expect(sidebarVersion(out, { step: "failed", version: "0.1.1", reason: "x" })).toEqual({ line: "Semper 0.1.1 is out", url: RELEASE_PAGE });
  });

  it("the switch's note says that the app downloads too", () => {
    expect(checkNote(true, true)).toBe(CHECK_APP_NOTE);
    expect(CHECK_APP_NOTE).toContain("It installs only when you click.");
    expect(checkNote(false, true)).toBe(CHECK_OFF_NOTE);
  });
});
