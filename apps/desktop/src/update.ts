// Updating the app from inside it (DECISIONS 406): what may update itself,
// what the updater may ask for, and the steps from "a newer Semper is out" to
// "restart". No Electron, so the tests run in plain Node (test/update.test.ts).
// src/updater.ts is the part that downloads and installs.
//
// The page starts it: the daemon asks GitHub for the newest release once a day
// (DECISIONS 157), and the page hands over what it heard. With that check
// turned off, the page hands over nothing, so nothing is downloaded. Nothing
// installs without a click.

/** Where an update stands. The page shows it; null there means that this app does not update itself. */
export type UpdateState =
  | { step: "idle" }
  /** This app is the newest already: an older Semper, started elsewhere, answers the page. */
  | { step: "current"; version: string }
  | { step: "downloading"; version: string; /** From 0 to 1, or null before the first word. */ part: number | null }
  | { step: "ready"; version: string }
  | { step: "restarting"; version: string }
  | { step: "failed"; version: string; reason: string };

/** What finds, downloads and installs an update. */
export interface Engine {
  /** The newest release's version, or null when it is not newer than this app. */
  newest(): Promise<string | null>;
  download(onPart: (part: number) => void): Promise<void>;
  /** Closes Semper and opens the new one. It comes back only when that failed. */
  install(): Promise<void>;
}

const VERSION = /^(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})$/;

/**
 * A version a release has: three numbers and nothing after them. Every other
 * build is ours (0.0.0-239-gabc1234), and semver puts those below every
 * release, so an updater would replace them with one that is older.
 */
function numbers(v: unknown): [number, number, number] | null {
  const m = typeof v === "string" ? VERSION.exec(v) : null;
  if (!m) return null;
  const n: [number, number, number] = [Number(m[1]), Number(m[2]), Number(m[3])];
  return n.some((x) => x > 0) ? n : null;
}

/** Whether release a is newer than release b. Never for anything that is not a release. */
export function newer(a: unknown, b: unknown): boolean {
  const x = numbers(a);
  const y = numbers(b);
  if (!x || !y) return false;
  for (const i of [0, 1, 2] as const) if (x[i] !== y[i]) return x[i] > y[i];
  return false;
}

export interface ThisApp {
  platform: string;
  packaged: boolean;
  version: string;
  /** app-update.yml is in the package: it says where the releases are. */
  feed: boolean;
  /** Homebrew installed it, so Homebrew updates it. */
  homebrew?: boolean;
  /** The AppImage this runs from (APPIMAGE). */
  appImage?: string;
  /** What electron-builder wrote in resources/package-type: "deb". */
  packageType?: string;
}

/** Whether this app can replace itself with a newer release. */
export function offersUpdates(a: ThisApp): boolean {
  if (!a.packaged || !a.feed || a.homebrew || !numbers(a.version)) return false;
  if (a.platform === "linux") return !!a.appImage || a.packageType === "deb";
  return a.platform === "darwin" || a.platform === "win32";
}

const RELEASES = "/dalton-hq/semper/releases";

/**
 * What the updater may ask for: Semper's releases on github.com, and the
 * hosts GitHub sends a download on to. Every request passes here, also after
 * a redirect. trial is the stand-in for GitHub of a build made to try this out.
 */
export function mayFetch(url: string, trial: string | null = null): boolean {
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return false;
  }
  if (trial && u.protocol === "http:" && u.host === trial) return true;
  if (u.protocol !== "https:" || u.port !== "" || u.username !== "" || u.password !== "") return false;
  if (u.hostname === "github.com") return u.pathname === `${RELEASES}.atom` || u.pathname.startsWith(`${RELEASES}/`);
  return u.hostname.endsWith(".githubusercontent.com");
}

/**
 * The stand-in for GitHub that app-update.yml names, on this computer only.
 * No release has one: scripts/check-update.py writes it into its own copy.
 */
export function trialHost(feed: string): string | null {
  return /^host: ['"]?(127\.0\.0\.1:\d{1,5})['"]?\s*$/m.exec(feed)?.[1] ?? null;
}

const KEPT_HEADERS = new Set(["accept", "accept-encoding", "cache-control", "range"]);

/**
 * The headers a request goes out with. electron-updater makes up a lasting id
 * for each computer and sends it every time (x-user-staging-id), and Chromium
 * adds the system and the languages. Semper sends its name and version.
 */
export function cleanHeaders(headers: Record<string, string>, version: string): Record<string, string> {
  const out: Record<string, string> = { "User-Agent": `semper/${version}` };
  for (const [name, value] of Object.entries(headers)) if (KEPT_HEADERS.has(name.toLowerCase())) out[name] = value;
  return out;
}

/** Why it did not work, in one or two plain sentences. */
export function plainReason(err: unknown): string {
  const e = err as { message?: unknown; code?: unknown } | undefined;
  const text = typeof e?.message === "string" ? e.message : String(err);
  const code = typeof e?.code === "string" ? e.code : "";
  if (code === "ERR_CHECKSUM_MISMATCH" || /checksum mismatch/.test(text)) return "The download was not the file Semper released, so it was not opened.";
  if (code === "ERR_UPDATER_CHANNEL_FILE_NOT_FOUND" || text === NOT_YET) return NOT_YET;
  if (/code signature|not signed by the application owner/i.test(text)) return "The download was not signed by Dalton AI, so it was not installed.";
  if (/read-only volume/i.test(text)) return "Semper runs from a place it cannot change. Move it to the Applications folder, then open it from there.";
  if (/ENOSPC|no space left/i.test(text)) return "The disk is full.";
  if (/EACCES|EPERM/.test(text)) return "This account may not change the folder Semper is in.";
  if (/net::ERR_BLOCKED_BY_CLIENT/.test(text)) return "GitHub sent the download on to an address Semper does not know.";
  if (/net::ERR_|ENOTFOUND|ECONN|ETIMEDOUT|EAI_AGAIN|HttpError|status 5\d\d/.test(text)) return "Semper could not reach GitHub.";
  const line = (text.split(/\r?\n/, 1)[0] ?? "").trim().replace(/\.+$/, "");
  return `The updater said: ${line.length > 200 ? `${line.slice(0, 199)}…` : line || "nothing"}.`;
}

const NOT_YET = "GitHub has no update for this app yet.";

/** A failed update is tried again by itself after this long, not before. */
export const RETRY_AFTER_MS = 60 * 60_000;

export interface UpdatesOptions {
  /** Makes the engine, once, when there is something to download. */
  engine(): Promise<Engine>;
  /** This app's version. */
  running: string;
  /** Hears every change of the state. */
  say(state: UpdateState): void;
  now?(): number;
}

/** One update at a time, from hearing of it to the restart. */
export class Updates {
  state: UpdateState = { step: "idle" };
  private made: Promise<Engine> | undefined;
  private failedAt = 0;

  constructor(private readonly o: UpdatesOptions) {}

  private now(): number {
    return (this.o.now ?? Date.now)();
  }

  private to(state: UpdateState): void {
    this.state = state;
    this.o.say(state);
  }

  private engine(): Promise<Engine> {
    return (this.made ??= this.o.engine());
  }

  /** The daemon heard of this version. Downloads it, unless it is here, on its way, or failed a moment ago. */
  async look(version: unknown): Promise<void> {
    if (!numbers(version)) return;
    const v = version as string;
    const s = this.state;
    if (!newer(v, this.o.running)) {
      if (s.step === "idle") this.to({ step: "current", version: this.o.running });
      return;
    }
    if (s.step === "downloading" || s.step === "restarting") return;
    if (s.step === "ready" && !newer(v, s.version)) return;
    if (s.step === "failed" && !newer(v, s.version) && this.now() - this.failedAt < RETRY_AFTER_MS) return;
    await this.get(v);
  }

  /** The person said to try again. */
  async retry(): Promise<void> {
    if (this.state.step === "failed") await this.get(this.state.version);
  }

  private async get(version: string): Promise<void> {
    let shown = -1;
    this.to({ step: "downloading", version, part: null });
    try {
      const engine = await this.engine();
      const found = await engine.newest();
      if (!found || !newer(found, this.o.running)) throw new Error(NOT_YET);
      version = found;
      await engine.download((part) => {
        const percent = Math.floor(Math.min(1, Math.max(0, part)) * 100);
        if (!(percent > shown) || this.state.step !== "downloading") return;
        shown = percent;
        this.to({ step: "downloading", version, part: percent / 100 });
      });
      this.to({ step: "ready", version });
    } catch (err) {
      this.fail(version, err);
    }
  }

  /** The person's click: closes Semper and opens the new one. */
  async restart(): Promise<void> {
    if (this.state.step !== "ready") return;
    const { version } = this.state;
    this.to({ step: "restarting", version });
    try {
      await (await this.engine()).install();
    } catch (err) {
      this.fail(version, err);
    }
  }

  private fail(version: string, err: unknown): void {
    this.failedAt = this.now();
    this.to({ step: "failed", version, reason: plainReason(err) });
  }
}
