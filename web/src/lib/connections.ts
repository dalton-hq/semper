// The agent platforms in Settings, Connections: a small typed catalog, and the
// status of each in words and a light. Pure: the screen passes the provider
// status and the time.
import { ProviderHealth, type ProviderStatus, type ProviderStop } from "../gen/semper/v1/semper_pb";
// Hermes Agent's own icon, from its repository, emitted as a file so the built app can be checked against it.
import claudeIcon from "../assets/marks/gilbarbara/claude-icon.svg?no-inline";
import openaiLight from "../assets/marks/svgl/openai-light.svg?no-inline";
import openaiDark from "../assets/marks/svgl/openai-dark.svg?no-inline";
import hermesIcon from "../assets/marks/hermes-agent/icon-master.svg?no-inline";
import semperBot from "../../../assets/brand/semper-bot.svg?no-inline";
import type { LightState } from "./lights";
import { providerName, toDate } from "./proto";
import { OFFICIAL_PROVIDER, officialLine } from "./official";
import { SEMPER_PROVIDER } from "./bots";
import { LOCAL_PROVIDER } from "./ownBots";
import { ago } from "./time";

/**
 * How far Semper is from talking to a platform. Only "live" ones are offered
 * (DECISIONS 405): "soon" and "later" have code here, but nobody can turn
 * them on in the app yet. One that is on already keeps working.
 */
export type Availability = "live" | "soon" | "later" | "no-api";

/**
 * A maker's own logo (DECISIONS 185, 187, 188, 401). To add one: put its file
 * under assets/marks, list it in testdata/logos/permitted.json with its source,
 * SHA-256 and basis, add its notice (THIRD_PARTY_NOTICES.md) and a DECISIONS
 * line, then set `logo` on the platform. Without a basis it never shows. When
 * its maker asks, take `logo` off again: the letters come back.
 */
export interface PlatformLogo {
  /** The image, as the build imports it: for both themes, or for a light surface when `srcDark` is set. */
  src: string;
  /** The owner's file for a dark surface, when the kit gives one. */
  srcDark?: string;
  /** "mono" marks draw in the text color; "color" marks keep their own colors. */
  tone: "mono" | "color";
  /** What it stands on: its maker's published rule, or common use without approval. Empty: the logo never shows. */
  basis: string;
}

export interface Platform {
  id: string;
  name: string;
  /** The provider id in Semper, once there is an adapter. */
  provider?: string;
  availability: Availability;
  /**
   * Semper's mark for it (DECISIONS 173): the platform's initial, or two
   * letters where two platforms share one, drawn in a tile in Semper's tokens.
   */
  monogram: string;
  /** The provider mark, when listed. Otherwise use the glyph or the monogram. */
  logo?: PlatformLogo;
  /** Semper's drawing for something that has no maker: a script on this computer. */
  glyph?: "terminal";
  /** Why Semper cannot read it, when that is worth one honest line (DECISIONS 088). */
  note?: string;
  /** Where the person finds it instead. */
  link?: { label: string; href: string };
  /**
   * The tool's official release notes, for a link the person opens; Semper
   * fetches nothing from it (DECISIONS 150). Or, when it has none, why.
   */
  releaseNotes?: { href: string } | { none: string };
  /** Why Semper shows no version for it, when the tool gives none (DECISIONS 149). */
  noVersion?: string;
}

/** Claude's scheduled work that no app can read from outside (DECISIONS 088). */
const NO_WAY = "Claude has no way for other apps to read these yet.";

/** Claude's APIs have no version a client can read: only the dated API version Semper sends. */
const CLAUDE_NO_VERSION = "Claude does not say its version, so Semper cannot tell when it changes.";

/**
 * Grok Bot's mark: the file from SpaceXSI's official logo kit, unchanged,
 * under assets/marks/grok (DECISIONS 188). SpaceXSI's guidelines allow its logo to name its
 * service, exactly as its kit gives it. One file in grok/ for both themes, or
 * grok/on-light/ and grok/on-dark/, plus its entry in permitted.json.
 */
export const GROK_KIT = import.meta.glob<string>("../assets/marks/grok/**/*.{svg,png}", { query: "?no-inline", import: "default", eager: true });

export const GROK_BASIS =
  "owner's guideline https://x.ai/legal/brand-guidelines, the file exactly as SpaceXSI's logo kit gives it, to name Grok Bot, read 2026-11-17 (DECISIONS 188).";

/**
 * A logo from a kit's files, by where they sit: one file in the folder shows
 * on both themes; on-light/ and on-dark/ hold a pair, one file each. When it
 * cannot tell which file is which, there is no logo and the tile stays.
 */
export function kitLogo(files: Record<string, string>, basis: string): PlatformLogo | undefined {
  const at = (folder: RegExp) => Object.entries(files).filter(([path]) => folder.test(path));
  const any = at(/\/grok\/[^/]+$/);
  const light = at(/\/grok\/on-light\/[^/]+$/);
  const dark = at(/\/grok\/on-dark\/[^/]+$/);
  if (any.length === 1 && light.length === 0 && dark.length === 0) return { src: any[0]![1], tone: "color", basis };
  if (any.length === 0 && light.length === 1 && dark.length === 1) return { src: light[0]![1], srcDark: dark[0]![1], tone: "color", basis };
  return undefined;
}

// Shown to name the platform, without its maker's approval (DECISIONS 401).
const COMMON_USE = "common use, not approved by its owner (DECISIONS 401)";
const claudeLogo: PlatformLogo = { src: claudeIcon, tone: "color", basis: COMMON_USE };
const openaiLogo: PlatformLogo = { src: openaiLight, srcDark: openaiDark, tone: "color", basis: COMMON_USE };
const grokLogo = kitLogo(GROK_KIT, GROK_BASIS);

/**
 * Every platform Settings lists, in order: the six that come first
 * (FIRST_PLATFORMS), then the rest, which fold under More platforms while not
 * in use (DECISIONS 280). Add new ones here.
 */
export const PLATFORMS: readonly Platform[] = [
  {
    id: "grokbot",
    name: "Grok Bot",
    provider: OFFICIAL_PROVIDER,
    availability: "live",
    monogram: "G",
    ...(grokLogo ? { logo: grokLogo } : {}),
    releaseNotes: { none: "Grok Bot has no public release notes." },
    noVersion: "Grok Bot does not say its version.",
  },
  {
    id: "hermesagent",
    name: "Hermes Agent",
    provider: "hermes",
    availability: "live",
    monogram: "H",
    // Its own icon, the file from its repository, unchanged (DECISIONS 185).
    logo: {
      src: hermesIcon,
      tone: "color",
      basis:
        "common use, not approved by its owner (DECISIONS 185, 187). Nous Research publishes no brand page or logo rules. The icon is assets/icon-master.svg in https://github.com/NousResearch/hermes-agent, under the MIT license, read 2026-11-17.",
    },
    releaseNotes: { href: "https://github.com/NousResearch/hermes-agent/releases" },
  },
  // The person's own, on this computer: nothing to turn on (DECISIONS 353).
  { id: "own", name: "Your own bots", provider: LOCAL_PROVIDER, availability: "live", monogram: "Y", glyph: "terminal" },
  // The Semper connector (DECISIONS 198, 203): their agents report to Semper. Soon (DECISIONS 405).
  { id: "duet", logo: claudeLogo, name: "Claude Duet", provider: "claude-duet", availability: "soon", monogram: "CU", noVersion: "Claude Duet does not say its version." },
  { id: "dots", logo: openaiLogo, name: "OpenAI dots", provider: "openai-dots", availability: "soon", monogram: "OD", noVersion: "OpenAI dots do not say their version." },
  { id: "muse", name: "Meta Muse", provider: "meta-muse", availability: "soon", monogram: "M", noVersion: "Muse does not say its version." },
  // From here on, More platforms (DECISIONS 280): folded while not in use.
  // Runs where the person put it, or at its maker's (DECISIONS 336).
  { id: "rakazo", name: "Rakazo", provider: "rakazo", availability: "later", monogram: "R", noVersion: "Rakazo does not say its version." },
  {
    id: "claude",
    logo: claudeLogo,
    name: "Claude Managed Agents",
    provider: "claude",
    availability: "later",
    monogram: "CM",
    releaseNotes: { href: "https://platform.claude.com/docs/en/release-notes/overview" },
    noVersion: CLAUDE_NO_VERSION,
  },
  {
    id: "claudecode",
    logo: claudeLogo,
    name: "Claude Code routines",
    provider: "claude-routines",
    availability: "later",
    monogram: "CC",
    releaseNotes: { href: "https://code.claude.com/docs/en/changelog" },
    noVersion: CLAUDE_NO_VERSION,
  },
  {
    id: "claudedesktop",
    logo: claudeLogo,
    name: "Claude Desktop local tasks",
    provider: "claude-desktop",
    availability: "later",
    monogram: "CD",
    releaseNotes: { href: "https://support.claude.com/en/articles/12138966-release-notes" },
  },
  {
    id: "cowork",
    logo: claudeLogo,
    name: "Claude Cowork scheduled tasks",
    availability: "no-api",
    monogram: "C",
    note: `${NO_WAY} Find them under Scheduled in Claude's sidebar.`,
    link: { label: "Open Claude", href: "https://claude.ai/" },
  },
  {
    id: "chat",
    logo: claudeLogo,
    name: "Claude chat scheduled tasks",
    availability: "no-api",
    monogram: "C",
    note: `${NO_WAY} Find them under Scheduled in Claude's sidebar.`,
    link: { label: "Open Claude", href: "https://claude.ai/" },
  },
  {
    id: "chrome",
    logo: claudeLogo,
    name: "Claude in Chrome shortcuts",
    availability: "no-api",
    monogram: "C",
    note: `${NO_WAY} Scheduled shortcuts live in the extension's panel, under the clock.`,
    link: { label: "How shortcuts run", href: "https://support.claude.com/en/articles/12012173" },
  },
  // Through the Semper connector too (DECISIONS 198).
  { id: "mcpagent", name: "Another MCP agent", provider: "mcp-agent", availability: "live", monogram: "A" },
  { id: "openclaw", name: "OpenClaw", availability: "later", monogram: "O" },
];

/**
 * The platforms that come first wherever platforms are listed (DECISIONS 280):
 * Settings, Connections, the first run, Rules and Usage. Every other platform
 * folds under More platforms while it is not in use. Only the place changes:
 * each row looks like every other.
 */
export const FIRST_PLATFORMS: readonly string[] = ["grokbot", "hermesagent", "own", "duet", "dots", "muse"];

/** On in this browser, every platform Semper has code for is offered: for whoever helps test one that comes soon (docs/CONNECTOR.md). */
export const EARLY_KEY = "semper.early";

/** Whether the app offers to connect this platform (DECISIONS 405). */
export function offered(p: Platform): boolean {
  if (p.availability === "live") return true;
  if (!p.provider) return false;
  try {
    return window.localStorage.getItem(EARLY_KEY) === "on";
  } catch {
    return false; // storage is off
  }
}

/** Whether a platform, by its id or its provider, is one of the first. */
export function comesFirst(key: string): boolean {
  return firstRank(key) >= 0;
}

function firstRank(key: string): number {
  const p = PLATFORMS.find((x) => x.id === key) ?? platformFor(key);
  return p ? FIRST_PLATFORMS.indexOf(p.id) : -1;
}

/**
 * Whether a platform is in use or needs the person, so it never hides under
 * More platforms: connected or on (a sign-in, or the connector turned on,
 * even while it waits for a connection), or stopped, which is a problem light
 * or Waiting for you. One Semper stopped reading keeps only its history: not in use.
 */
export function platformInUse(status: ProviderStatus | undefined, on = false): boolean {
  if (on) return true;
  if (!status) return false;
  return status.credentialSource !== "" || status.health === ProviderHealth.STOPPED;
}

/**
 * A list of platforms split for More platforms: what shows (the first in
 * their order, then each one in use in the list's order) and what folds (the
 * rest, in the list's order).
 */
export function foldPlatforms<T>(items: readonly T[], key: (t: T) => string, inUse: (t: T) => boolean): { shown: T[]; more: T[] } {
  const first = items.filter((t) => comesFirst(key(t))).sort((a, b) => firstRank(key(a)) - firstRank(key(b)));
  const rest = items.filter((t) => !comesFirst(key(t)));
  return { shown: [...first, ...rest.filter(inUse)], more: rest.filter((t) => !inUse(t)) };
}

/** The fold's name, with how many platforms it holds. */
export function moreLabel(count: number): string {
  return `More platforms (${count})`;
}

/**
 * The providers Semper runs now. A provider it stopped (disconnected) stays
 * in the status list for its history, with no sign-in source: it is not
 * connected, so it gets no mark, no warning and no say in the first run.
 */
export function connectedOnly(providers: readonly ProviderStatus[]): ProviderStatus[] {
  return providers.filter((p) => p.credentialSource !== "");
}

/**
 * Semper itself, for the bots it runs (DECISIONS 339): its app icon's mark,
 * drawn for 16 to 20 px (tools/brand/draw.py, DECISIONS 404). There is
 * nothing to connect, so no list of platforms has it.
 */
const SEMPER: Platform = {
  id: "semper",
  name: "Semper",
  provider: SEMPER_PROVIDER,
  availability: "live",
  monogram: "S",
  logo: { src: semperBot, tone: "color", basis: "Semper's own mark" },
};

/** The platform behind a provider id, for its mark next to agents. */
export function platformFor(provider: string): Platform | undefined {
  if (provider === SEMPER_PROVIDER) return SEMPER;
  // Old history says "grokbot": the same tile as its agents have now.
  const id = provider === "grokbot" ? OFFICIAL_PROVIDER : provider;
  return PLATFORMS.find((p) => p.provider === id);
}

/** A logo needs a recorded basis. Otherwise the platform keeps its letters. */
export function permittedLogo(p: Platform): PlatformLogo | undefined {
  return p.logo && p.logo.basis.trim() !== "" ? p.logo : undefined;
}

export interface ConnectionAction {
  /**
   * "none": nothing to click here, and the line says why.
   * "allow": turn a kind of call the provider refused back on, after a confirm (DECISIONS 180).
   * "guide": official mode's setup (DECISIONS 175).
   */
  kind: "retry" | "check" | "connect" | "disconnect" | "allow" | "guide" | "none";
  label: string;
  disabled: boolean;
  /** "allow": the stop to turn back on (ProviderStop.scope). */
  scope?: string;
}

export interface ConnectionView {
  light: LightState;
  /** The state in a word or two, next to the light. */
  state: string;
  /** One line: what is going on, and what to do about it. */
  line: string;
  /** A second, quieter line: what the provider said, when it refused Semper. */
  detail?: string;
  action: ConnectionAction;
}

/** The Semper team's switch in the latest release (DECISIONS 181). */
const STOPPED_REMOTE = "remote";
/** The provider refused Semper itself (DECISIONS 180). */
const STOPPED_REFUSED = "refused";

/** "Hermes refused Semper's sends. Semper will not try another way." */
export function refusedLine(provider: string, what: string): string {
  return `${providerName(provider)} refused Semper's ${what || "calls"}. Semper will not try another way.`;
}

/** What the provider said when it refused Semper: "Hermes answered HTTP 403: Forbidden." */
export function refusedDetail(provider: string, s: ProviderStop): string | undefined {
  const name = providerName(provider);
  const said = s.message.trim().replace(/[.\s]+$/, "");
  if (s.status === 200) return said ? `${name} answered: ${said}.` : undefined;
  if (s.status > 0) return said ? `${name} answered HTTP ${s.status}: ${said}.` : `${name} answered HTTP ${s.status}.`;
  return said ? `${name} answered: ${said}.` : undefined;
}

/** The remote switch in words, with the reason the release gave. */
export function remoteLine(provider: string, message: string): string {
  const why = message.trim().replace(/[.\s]+$/, "");
  const what = provider === OFFICIAL_PROVIDER ? "Grok Bot's official mode" : providerName(provider);
  return `The Semper team switched ${what} off for every Semper${why ? `: ${why}` : ""}. It comes back when a newer release says so.`;
}

/** The stop that stops every call, the remote switch first. */
function allStop(p: ProviderStatus): ProviderStop | undefined {
  const all = p.stops.filter((s) => s.scope === "all");
  return all.find((s) => s.cause === STOPPED_REMOTE) ?? all[0];
}

/** Why Semper calls nothing on a STOPPED provider, as a row's light, words and action. */
function stoppedView(p: ProviderStatus): ConnectionView {
  const stop = allStop(p);
  switch (p.reason) {
    case STOPPED_REMOTE:
      return { light: "failed", state: "Switched off", line: remoteLine(p.provider, stop?.message ?? ""), action: { kind: "none", label: "", disabled: true } };
    case STOPPED_REFUSED:
      return {
        light: "failed",
        state: "Stopped",
        line: refusedLine(p.provider, stop?.what || "reads"),
        detail: stop ? refusedDetail(p.provider, stop) : undefined,
        action: stop?.canAllowAgain === false ? { kind: "none", label: "", disabled: true } : { kind: "allow", label: "Turn back on", disabled: false, scope: stop?.scope ?? "all" },
      };
    default:
      // A plain sentence: it could not start, such as Semper not reading the app's version.
      return { light: "failed", state: "Not started", line: p.reason, action: { kind: "retry", label: "Retry", disabled: false } };
  }
}

/** One kind of call the provider refused while the rest still works, as a line under its row. */
export interface StopLine {
  scope: string;
  text: string;
  detail?: string;
  canAllowAgain: boolean;
}

/** The stops of single kinds of calls (sends, answers...). A stop of every call is the row itself. */
export function stopLines(p: ProviderStatus): StopLine[] {
  return p.stops
    .filter((s) => s.scope !== "all")
    .map((s) => ({ scope: s.scope, text: refusedLine(p.provider, s.what || s.scope), detail: refusedDetail(p.provider, s), canAllowAgain: s.canAllowAgain }));
}

/** Why a message to this provider's agents cannot go now, or undefined when it can (DECISIONS 180, 181). */
export function sendStopped(p: ProviderStatus | undefined): string | undefined {
  if (!p) return undefined;
  if (p.health === ProviderHealth.STOPPED) return stoppedView(p).line;
  const sends = p.stops.find((s) => s.scope === "sends" || s.scope === "all");
  return sends ? refusedLine(p.provider, sends.what || sends.scope) : undefined;
}

/** A stopped provider in one line for the sidebar's foot, with its light. */
export function stoppedSidebarLine(p: ProviderStatus): { text: string; light: LightState } | undefined {
  if (p.health === ProviderHealth.STOPPED) {
    const v = stoppedView(p);
    return { text: v.line, light: v.light };
  }
  const first = stopLines(p)[0];
  return first ? { text: first.text, light: "failed" } : undefined;
}

const AVAILABILITY_WORDS: Record<Exclude<Availability, "live">, string> = {
  soon: "Soon",
  later: "Coming later",
  "no-api": "No API yet",
};

/** A platform Semper cannot connect to yet: Connect stays off. */
export function plannedConnection(p: Platform): ConnectionView {
  if (p.note) {
    return { light: "quiet", state: "Not readable", line: p.note, action: { kind: "connect", label: "Connect", disabled: true } };
  }
  // Nothing to click, so no button that does nothing (DECISIONS 405).
  if (p.availability === "soon") return { light: "quiet", state: AVAILABILITY_WORDS.soon, line: "", action: { kind: "none", label: "", disabled: true } };
  return {
    light: "quiet",
    state: "Not connected",
    line: p.availability === "live" ? "" : AVAILABILITY_WORDS[p.availability],
    action: { kind: "connect", label: "Connect", disabled: true },
  };
}

/** Hermes signs in with a key, not an app: what to do when it is refused. */
const HERMES_KEY_REFUSED = "Hermes refused Semper's key. Connect again with API_SERVER_KEY from ~/.hermes/.env.";
/** Claude Managed Agents signs in with an API key from the Claude Console. */
const CLAUDE_KEY_REFUSED = "Claude refused Semper's API key. Connect again with a key from the Claude Console.";

/** The daemon's reason code for a certificate that did not pass the check (DECISIONS 109). */
const CERTIFICATE = "certificate: ";

/**
 * A provider's agents sleep and Semper leaves them so. Quiet,
 * not a problem: what happens next, in one line.
 */
export function asleepLine(p: ProviderStatus): string {
  return `${providerName(p.provider)}'s agents are asleep. They wake when one runs or when you open one.`;
}

/** What failed and what to try (DESIGN 9). Undefined when the provider is fine, asleep or not checked yet. */
export function providerProblem(p: ProviderStatus): string | undefined {
  const name = providerName(p.provider);
  switch (p.health) {
    case ProviderHealth.AUTH_EXPIRED:
      if (p.provider === "hermes") return HERMES_KEY_REFUSED;
      if (p.provider === "claude") return CLAUDE_KEY_REFUSED;
      return `${name} sign-in expired. Open the ${name} app, then click Retry.`;
    case ProviderHealth.DISCONNECTED:
      return `Semper cannot reach ${name}. Check your connection, then click Retry.`;
    case ProviderHealth.DEGRADED:
      if (p.reason === "gap") return `${name} history may be incomplete. Semper keeps reading.`;
      if (p.reason.startsWith(CERTIFICATE)) {
        return `Semper stopped reading ${name}: ${p.reason.slice(CERTIFICATE.length)}. The key was not sent. Fix the certificate on the server, then click Retry.`;
      }
      return p.reason
        ? `${name} is not answering well: ${p.reason}. What you see may be out of date.`
        : `${name} is not answering well. What you see may be out of date.`;
    default:
      return undefined;
  }
}

/**
 * Grok Bot's row (DECISIONS 175): off, Connect opens the guide; on, its agents
 * report, and the action opens the guide again.
 */
export function officialConnection(on: boolean, agents: number, status?: ProviderStatus): ConnectionView {
  const guide = { kind: "guide", label: "Open the guide", disabled: false } as const;
  // Switched off by the latest release (DECISIONS 181): nothing goes to a routine, and the MCP server is stopped.
  if (status?.health === ProviderHealth.STOPPED) return { ...stoppedView(status), action: guide };
  if (!on) {
    return {
      light: "quiet",
      state: "Not connected",
      line: "Your agents report to Semper through its tools, and your answers go back through each agent's own routine.",
      action: { kind: "guide", label: "Connect", disabled: false },
    };
  }
  return { light: "ran", state: "Official mode", line: officialLine(agents), action: guide };
}

/**
 * A stand-in's words in lab mode (DECISIONS 235, 274): the lab runs every
 * platform as a local stand-in, and says so instead of "Demo mode".
 */
function labStandIn(tool: string, made: string, nothing: string): string {
  return `Lab mode: the lab's stand-in for ${tool}, with ${made}. ${nothing}`;
}

/**
 * Hermes Agent's row (docs/HERMES_API.md). Undefined status: not connected, so
 * Connect opens the form. Hermes runs on this computer or on another machine
 * over https (DECISIONS 109) and signs in with its API key, which Semper keeps
 * in the keychain.
 */
export function hermesConnection(p: ProviderStatus | undefined, now: Date): ConnectionView {
  return keyedConnection(p, now, "Connect a Hermes Agent on this computer, or on another machine over https.", "Hermes");
}

/**
 * Claude Managed Agents' row (docs/CLAUDE_API.md). Undefined status: not
 * connected, so Connect opens the form for a Claude API key.
 */
export function claudeConnection(p: ProviderStatus | undefined, now: Date): ConnectionView {
  return keyedConnection(p, now, "Connect with a Claude API key. Semper reads every agent in its workspace.", "Claude");
}

/** A provider that signs in with a key Semper keeps in the keychain. */
function keyedConnection(p: ProviderStatus | undefined, now: Date, notConnected: string, name: string): ConnectionView {
  if (!p || !p.credentialSource) {
    return {
      light: "quiet",
      state: "Not connected",
      line: notConnected,
      action: { kind: "connect", label: "Connect", disabled: false },
    };
  }
  const problem = providerProblem(p) ?? "";
  switch (p.health) {
    case ProviderHealth.OK: {
      const checked = toDate(p.lastPollAt) ?? toDate(p.lastOkAt);
      return {
        light: "ran",
        state: "Connected",
        line: checked ? `Checked ${ago(checked, now)}.` : "Connected.",
        action: { kind: "check", label: "Check now", disabled: false },
      };
    }
    case ProviderHealth.AUTH_EXPIRED:
      return { light: "failed", state: "Key refused", line: problem, action: { kind: "connect", label: "Connect again", disabled: false } };
    case ProviderHealth.STOPPED:
      if (p.reason === STOPPED_REMOTE || p.reason === STOPPED_REFUSED) return stoppedView(p);
      // Set up, but its key is not in the keychain, or the keychain says no: the rest of Semper runs (DECISIONS 319).
      return { light: "failed", state: "Not started", line: p.reason, action: { kind: "connect", label: "Connect again", disabled: false } };
    case ProviderHealth.DEGRADED:
    case ProviderHealth.DISCONNECTED:
      return { light: "failed", state: "Degraded", line: problem, action: { kind: "retry", label: "Retry", disabled: false } };
    case ProviderHealth.ASLEEP:
      // Quiet: Semper leaves them asleep; the click is the person's intent and wakes them.
      return { light: "quiet", state: "Asleep", line: asleepLine(p), action: { kind: "check", label: "Wake now", disabled: false } };
    default:
      return {
        light: "quiet",
        state: "Not checked yet",
        line: `Semper reads ${name} a few seconds after it connects.`,
        action: { kind: "check", label: "Check now", disabled: false },
      };
  }
}

/**
 * Claude Desktop's local tasks (DECISIONS 087): off until the person turns
 * them on. Semper reads Claude's folder on this computer and never writes there.
 */
export function desktopConnection(p: ProviderStatus | undefined, now: Date): ConnectionView {
  if (!p || !p.credentialSource) {
    return {
      light: "quiet",
      state: "Off",
      line: "Semper can read your local scheduled tasks and the sessions their runs made, from Claude's folder on this computer. It never writes there.",
      action: { kind: "connect", label: "Turn on", disabled: false },
    };
  }
  const off: ConnectionAction = { kind: "disconnect", label: "Turn off", disabled: false };
  if (p.health === ProviderHealth.DEGRADED || p.health === ProviderHealth.DISCONNECTED) {
    return { light: "failed", state: "Degraded", line: "Semper cannot read Claude's folder right now. It keeps trying.", action: off };
  }
  if (p.health === ProviderHealth.STOPPED) return { light: "failed", state: "Not started", line: p.reason, action: off };
  const checked = toDate(p.lastPollAt) ?? toDate(p.lastOkAt);
  return { light: "ran", state: "On", line: checked ? `Checked ${ago(checked, now)}.` : "On.", action: off };
}

/** Where Semper reads the local tasks, and what it does not do. */
export function desktopMeta(p: ProviderStatus): string {
  const where = p.address ? `Reads ${p.address}.` : "Reads Claude's folder.";
  return `${where} Never writes there. Which session belongs to which task is a guess, marked inferred.`;
}

/** Where Semper reads Hermes and where its key is. Never the key. */
export function hermesMeta(p: ProviderStatus, lab = false): string {
  if (p.credentialSource === "mock" && lab) return labStandIn("Hermes", "a made-up agent", "Nothing reaches a real Hermes.");
  if (p.credentialSource === "mock") return "Demo mode: a mock Hermes with a made-up agent. Nothing reaches a real Hermes.";
  const where = p.address ? `Reads Hermes at ${p.address}.` : "Reads Hermes on this computer.";
  return `${where} The key is in your keychain.`;
}

/** The address the Connect form starts with: where Hermes listens by default. */
export const HERMES_DEFAULT_URL = "http://127.0.0.1:8642";

/** What the Connect form says under the address (DECISIONS 109). */
export const HERMES_ADDRESS_HINT = "On this computer, or an https address for a Hermes on another machine, such as the one tailscale serve gives you.";

/** Where Semper reads Claude and where its key is. Never the key. */
export function claudeMeta(p: ProviderStatus, lab = false): string {
  if (p.credentialSource === "mock" && lab) return labStandIn("Claude", "made-up agents", "Nothing reaches Claude.");
  if (p.credentialSource === "mock") return "Demo mode: a mock Claude with made-up agents. Nothing reaches Claude.";
  const where = p.workspaceId ? ` Console links open in the workspace ${p.workspaceId}.` : "";
  return `Reads Claude at https://api.anthropic.com. The key is in your keychain.${where}`;
}

/**
 * Claude Code routines' row (docs/CLAUDE_API.md 6). Semper can only start a
 * routine, so the row says so plainly, and it is never shown as broken: there
 * is nothing Semper reads that could fail. Add routine opens the form.
 */
export function routinesConnection(p: ProviderStatus | undefined, count: number): ConnectionView {
  const add: ConnectionAction = { kind: "connect", label: "Add routine", disabled: false };
  if (!p || !p.credentialSource) {
    return { light: "quiet", state: "Not connected", line: "Add a routine by its fire URL and token. Semper can start it; it cannot read what it did.", action: add };
  }
  if (p.health === ProviderHealth.STOPPED) return { light: "failed", state: "Not started", line: p.reason, action: add };
  return {
    light: "ran",
    state: count === 1 ? "1 routine" : `${count} routines`,
    line: "Semper starts them with what you type. Claude Code has no API to read what they did.",
    action: add,
  };
}

/** Where Semper starts routines and where their tokens are. Never a token. */
export function routinesMeta(p: ProviderStatus, lab = false): string {
  if (p.credentialSource === "mock" && lab) return labStandIn("Claude Code", "made-up routines", "Nothing reaches Claude.");
  if (p.credentialSource === "mock") return "Demo mode: made-up routines. Nothing reaches Claude.";
  return "Starts routines at https://api.anthropic.com. Each token is in your keychain.";
}
