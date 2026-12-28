// Runs: their lights, times, the message that asked for you, what they made.
import {
  MessageRole,
  RunState,
  type Artifact,
  type GetSnapshotResponse,
  type Message,
  type Run,
} from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";
import { pathWords, shownHost } from "./links";
import { TOOL_NAMES, toolFor } from "./tools";
import { toDate, toMs } from "./proto";
import { clock, dayOffset, duration, shortDate, weekday } from "./time";

export function runLight(run: Run): LightState {
  switch (run.state) {
    case RunState.SUCCEEDED:
      return "ran";
    case RunState.RUNNING:
      return "working";
    case RunState.FAILED:
      return "failed";
    case RunState.WAITING_HUMAN:
      return "needs";
    default:
      return "quiet";
  }
}

/** Your words wait in Semper until the agent takes them: nothing has started (DECISIONS 328). */
export function waitsForAgent(run: Run): boolean {
  return run.state === RunState.SENDING;
}

export function isOpen(run: Run): boolean {
  return run.state === RunState.RUNNING || run.state === RunState.SENDING || run.state === RunState.WAITING_HUMAN;
}

/** The time a run was last active: close, last activity, or open. */
export function runEnd(run: Run): Date | undefined {
  return toDate(run.closedAt) ?? toDate(run.lastActivityAt) ?? toDate(run.openedAt);
}

/** "Today 08:00", "Yesterday 08:01", "Tue 08:00", "2 Nov 08:00". */
export function runWhen(d: Date, now: Date): string {
  const off = dayOffset(d, now);
  if (off === 0) return `Today ${clock(d)}`;
  if (off === -1) return `Yesterday ${clock(d)}`;
  if (off > -7 && off < 0) return `${weekday(d)} ${clock(d)}`;
  return `${shortDate(d)} ${clock(d)}`;
}

/** How long a closed run took; empty for an open run. */
export function runDuration(run: Run): string {
  const opened = toMs(run.openedAt);
  const closed = toMs(run.closedAt);
  if (opened === undefined || closed === undefined) return "";
  return duration(closed - opened);
}

/** All runs in a snapshot, newest first. */
export function allRuns(snap: Pick<GetSnapshotResponse, "openRuns" | "recentRuns">): Run[] {
  return [...snap.openRuns, ...snap.recentRuns].sort((a, b) => (toMs(b.openedAt) ?? 0) - (toMs(a.openedAt) ?? 0));
}

/**
 * The entry id of the message that asked for you: in a run that waits for
 * you, the last message with an ask, else the last bot message.
 */
export function askedFor(run: Run, messages: Message[]): string | undefined {
  if (run.state !== RunState.WAITING_HUMAN) return undefined;
  const asks = messages.filter((m) => m.approval !== undefined || m.role === MessageRole.APPROVAL);
  const last = asks.at(-1) ?? messages.filter((m) => m.role === MessageRole.BOT).at(-1);
  return last?.entryId;
}

const KIND_WORDS: Record<string, string> = {
  github_pr: "pull request",
  linkedin_post: "LinkedIn post",
  doc: "doc",
  issue: "issue",
  email: "email",
  link: "link",
  other: "other",
};

export function artifactKindWords(kind: string): string {
  return KIND_WORDS[kind] ?? kind.replace(/_/g, " ");
}

/** What an artifact is, as a label ("Pull request"), or "" when its kind adds nothing. */
export function artifactKind(kind: string): string {
  if (kind === "" || kind === "link" || kind === "other") return "";
  const words = artifactKindWords(kind);
  return `${words.charAt(0).toUpperCase()}${words.slice(1)}`;
}

/** Under an artifact's title: "Pull request on github.com", or only the host when the kind adds nothing. */
export function artifactMeta(kind: string, url: string): string {
  const host = shownHost(url);
  if (!host) return artifactKindWords(kind);
  const what = artifactKind(kind);
  return what ? `${what} on ${host}` : host;
}

const KIND_PLURAL: Record<string, string> = {
  github_pr: "pull requests",
  linkedin_post: "LinkedIn posts",
  doc: "docs",
  issue: "issues",
  email: "emails",
};

/**
 * A run's cards in their order, those on one host together where the first
 * of them was: two or more make one card with a row each (DECISIONS 170).
 */
export function cardGroups<T extends { url: string }>(cards: readonly T[]): T[][] {
  const out: T[][] = [];
  const byHost = new Map<string, T[]>();
  for (const c of cards) {
    const host = shownHost(c.url).toLowerCase();
    const group = host ? byHost.get(host) : undefined;
    if (group) {
      group.push(c);
      continue;
    }
    const next = [c];
    if (host) byHost.set(host, next);
    out.push(next);
  }
  return out;
}

/**
 * A group's two lines: the tool, else the host; then how many of what, and
 * the host when the first line does not already say it ("8 issues on
 * github.com"). Kinds that differ, or say nothing, count as links.
 */
export function groupWords(cards: readonly { kind: string; url: string }[]): { title: string; meta: string } {
  const host = shownHost(cards[0]?.url ?? "");
  const tools = new Set(cards.map((c) => toolFor(c.url)));
  const tool = tools.size === 1 ? [...tools][0] : undefined;
  const kinds = new Set(cards.map((c) => c.kind));
  const kind = kinds.size === 1 ? [...kinds][0]! : "";
  const count = `${cards.length} ${KIND_PLURAL[kind] ?? "links"}`;
  return tool ? { title: TOOL_NAMES[tool], meta: `${count} on ${host}` } : { title: host, meta: count };
}

/**
 * A card's two lines: its title, else a name from its path, else its host;
 * then what and where it is. The same words never show twice.
 */
export function artifactWords(a: { kind: string; url: string; title: string }): { title: string; meta: string } {
  const meta = artifactMeta(a.kind, a.url);
  const title = a.title.trim() || pathWords(a.url) || shownHost(a.url) || a.url;
  return { title, meta: meta === title ? "" : meta };
}

/**
 * What a run made, as web links: the report's list (`reported`), else the
 * links Semper found in its messages, which carry their words as a title
 * (DECISIONS 152) and so cannot be told apart by it.
 */
export function runCards(run: Run): { cards: Artifact[]; reported: boolean } {
  const r = run.receipt;
  const reported = r !== undefined && r.artifacts.length > 0;
  return { cards: (reported ? r.artifacts : run.artifacts).filter((a) => isWebUrl(a.url)), reported };
}

export function isWebUrl(url: string): boolean {
  try {
    const u = new URL(url);
    return (u.protocol === "https:" || u.protocol === "http:") && u.host !== "";
  } catch {
    return false;
  }
}
