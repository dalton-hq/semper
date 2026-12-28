// Which Semper runs and whether a newer one is out, in words (DECISIONS 157).
// The daemon asks GitHub at most once a day; the page only reads what it
// learned (GetVersionStatus). Pure: "now" is always passed in.
import type { VersionStatus } from "../gen/semper/v1/semper_pb";
import { toDate } from "./proto";
import { whenWords } from "./updates";

/** Where a person downloads Semper. A fixed address: never one from an answer. */
export const RELEASE_PAGE = "https://github.com/dalton-hq/semper/releases/latest";

/**
 * Where the daemon serves the licenses of the code from others in Semper
 * (internal/licenses, DECISIONS 161). Public text, so it opens without a session.
 */
export const LICENSES_PATH = "/licenses.txt";
export const LICENSES_NOTE = "Semper is built with code from others, under their own licenses.";

/** The README's and the site's line, where the logos themselves show (DECISIONS 394). */
export const OWNERS_NOTE =
  "All product names, logos and brands are property of their respective owners. Semper is not affiliated with or endorsed by them.";

/** What the switch sends, said where it is turned on or off. */
export const CHECK_NOTE = "Once a day, Semper asks GitHub for its newest release. Nothing about you or your agents is sent.";
/** Off, the remote switch in Semper's releases cannot reach this Semper either (DECISIONS 181). */
export const CHECK_OFF_NOTE = "Off: Semper never asks GitHub about new versions, so it cannot hear if the Semper team switches a provider off for everyone.";

/** "Semper 0.1.0" */
export function thisVersion(st: VersionStatus): string {
  return `Semper ${st.version || "dev"}`;
}

/** What installs or updates Semper from nothing but a terminal (internal/install, DECISIONS 375). */
export const INSTALL_COMMAND = "curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh";

export interface NewerWords {
  /** "Semper 0.1.1 is out" */
  line: string;
  /** The release's title on GitHub, when it says more than its version. */
  name?: string;
  url: string;
  update: UpdateWords;
}

/** How to update this Semper: a line to run, by how it got here, and what the release page is for. */
export interface UpdateWords {
  line?: string;
  command?: string;
  link: string;
}

/**
 * The daemon knows how this Semper got here (update_command, DECISIONS 377).
 * The Mac app updates by download or by command alike. The semper command and
 * Homebrew's have their own line, and a download would only sit beside them.
 */
function updateWords(command: string): UpdateWords {
  const download = "Download it from GitHub";
  if (command === "") return { link: download };
  if (command === INSTALL_COMMAND) return { line: "Or run this in a terminal:", command, link: download };
  return { line: "To update, run this in a terminal:", command, link: "See it on GitHub" };
}

/** A newer release in words, while the check is on. */
export function newerRelease(st: VersionStatus | undefined): NewerWords | undefined {
  const n = st?.newer;
  if (!st || !n || !st.checkEnabled || st.whyNot) return undefined;
  const name = n.name.trim();
  const plain = name === "" || name === n.version || name === `v${n.version}`;
  return { line: `Semper ${n.version} is out`, ...(plain ? {} : { name }), url: RELEASE_PAGE, update: updateWords(st.updateCommand) };
}

/** The line under the version in Settings, when no newer release is out. */
export function checkLine(st: VersionStatus, now: Date): string | undefined {
  if (st.whyNot) return st.whyNot;
  if (!st.checkEnabled || newerRelease(st)) return undefined;
  const checked = toDate(st.checkedAt);
  if (!checked) return "GitHub has not answered yet. Semper asks shortly after it starts, then once a day.";
  const when = whenWords(checked, now);
  return `This is the newest version. Checked ${when}.`;
}

/** The note under the switch. */
export function checkNote(on: boolean): string {
  return on ? CHECK_NOTE : CHECK_OFF_NOTE;
}

/**
 * How often the page reads what the daemon knows of a newer Semper. The daemon
 * asks GitHub at most once a day; this read never reaches GitHub.
 */
export const VERSION_EVERY_MS = 30 * 60_000;
/** How often Settings reads it while the daemon has not heard from GitHub yet, such as right after the switch goes on. */
export const VERSION_SOON_MS = 5_000;

/** How long until the page reads the status again. `soon` while Settings shows it. */
export function versionReadEvery(st: VersionStatus | undefined, soon: boolean): number {
  return soon && st && st.checkEnabled && !st.whyNot && !st.checkedAt ? VERSION_SOON_MS : VERSION_EVERY_MS;
}

/** The sidebar's one quiet row: only while a newer release is out. */
export function sidebarVersion(st: VersionStatus | undefined): { line: string; url: string } | undefined {
  const n = newerRelease(st);
  return n ? { line: n.line, url: n.url } : undefined;
}
