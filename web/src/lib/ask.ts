// The box above the Inbox: which mode Enter uses, the line that
// says so before anything is sent, and how an Ask Semper answer's rows are
// drawn and where they lead. Pure.
import { composerLine, pickupCount, runWords } from "./official";
import { BotHealth, RunState, type AnswerRow } from "../gen/semper/v1/semper_pb";
import type { LightState } from "./lights";

export type BoxMode = "ask" | "send" | "note" | "everyone";

/** The mode menu's words for each mode. */
export const MODE_WORDS: Record<BoxMode, string> = { ask: "Ask Semper", send: "Send", note: "Pin a note", everyone: "Send to everyone" };

/** The slash word that turns each mode on from the text, for the modes that have one. */
export const SLASH_WORDS: Partial<Record<BoxMode, string>> = { ask: "/ask", send: "/send", note: "/note" };

const LAUNCHER_WORDS = ["ask", "send", "note"] as const;

/**
 * The slash word the text starts with, of `words`, and the text after it:
 * the one parser for the launcher's modes and a thread's commands
 * (DECISIONS 211). Any case; the word ends at a space or the end.
 */
export function slashWord<W extends string>(text: string, words: readonly W[]): { word: W; rest: string } | undefined {
  const t = text.trim();
  const m = /^\/([a-z]+)(?=\s|$)/i.exec(t);
  const word = m ? (m[1]!.toLowerCase() as W) : undefined;
  if (!m || !word || !words.includes(word)) return undefined;
  return { word, rest: t.slice(m[0].length).trim() };
}

/** True when the text starts with a slash word. */
export function hasSlashWord(text: string): boolean {
  return slashWord(text, LAUNCHER_WORDS) !== undefined;
}

/**
 * The mode the box is in when nothing chose another: Send with agents in the
 * chips, else Ask Semper. The box shows no chip for it (DECISIONS 120).
 */
export function defaultMode(picked: number): BoxMode {
  return picked > 0 ? "send" : "ask";
}

/**
 * The mode the box is in, and the text without its slash word.
 * A slash word the person typed wins (/ask, /send, /note); else the mode
 * they chose in the menu or under an answer; else agents in the chips mean
 * Send; else Ask Semper, which never wakes an agent. Send to everyone comes
 * only from a choice.
 */
export function boxMode(text: string, picked: number, chosen: BoxMode | null = null): { mode: BoxMode; text: string } {
  const t = text.trim();
  const m = slashWord(t, LAUNCHER_WORDS);
  if (m) return { mode: m.word, text: m.rest };
  if (chosen) return { mode: chosen, text: t };
  return { mode: defaultMode(picked), text: t };
}

export function namesInWords(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

/** What the line needs beyond the chips: how many agents a send to everyone reaches. */
export interface LineFacts {
  everyone?: number;
  /** How many of them only pick words up when they check in. */
  held?: number;
}

/** The most agents one message reaches (DECISIONS 050). */
const CAP = 10;

/** The line under the box: what Enter does, and how many agents it wakes. */
export function modeLine(mode: BoxMode, agents: readonly { name: string; provider: string; route?: string }[], holdMs: number, facts: LineFacts = {}): string {
  if (mode === "ask") return "Semper answers from what it has seen. No agent is woken.";
  if (mode === "note") {
    const who = agents.length === 0 ? "everyone" : namesInWords(agents.map((a) => a.name));
    return `Pins a note for ${who}. Nothing is sent now. Each agent gets it with your next message to it.`;
  }
  if (mode === "everyone") {
    const n = facts.everyone ?? 0;
    if (n === 0) return "None of your agents can get messages now.";
    if (n > CAP) return `You have ${n} agents. Semper sends to at most ${CAP} at once. Pick ${CAP}, or pin a note.`;
    const runs = runWords(n, facts.held ?? 0);
    return n === 1 ? `Sends to your 1 agent after a review. ${runs}` : `Sends to all ${n} agents after a review. ${runs}`;
  }
  if (agents.length === 0) return "Pick an agent to send to. Without one, Enter asks Semper.";
  const when = holdMs > 0 ? `in ${Math.round(holdMs / 1000)} s` : "now";
  if (agents.length === 1) {
    const [a] = agents as [(typeof agents)[number]];
    return composerLine(a.route ?? "", a.name) ?? `Sends to ${a.name} in ${a.provider} ${when}. 1 run.`;
  }
  return `Sends to ${agents.length} agents ${when}, each on its own. ${runWords(agents.length, pickupCount(agents.map((a) => a.route)))}`;
}

/** An answer row as a light: its run's, else its agent's. */
export function rowLight(r: AnswerRow): LightState {
  switch (r.runState) {
    case RunState.SUCCEEDED:
      return r.inferred ? "quiet" : "ran";
    case RunState.FAILED:
      return "failed";
    case RunState.SETTLED:
    case RunState.SENDING:
      return "quiet";
    case RunState.RUNNING:
      return "working";
    case RunState.WAITING_HUMAN:
      return "needs";
  }
  switch (r.health) {
    case BotHealth.NEEDS_YOU:
      return "needs";
    case BotHealth.MISSED:
      return "missed";
    case BotHealth.WORKING:
      return "working";
  }
  return "quiet";
}

export type RowLink = { kind: "url"; url: string } | { kind: "run"; runId: string } | { kind: "agent"; botKey: string };

/** Where a row leads: what it made, else its run, else its agent's thread. */
export function rowLink(r: AnswerRow): RowLink {
  if (/^https?:\/\//i.test(r.url)) return { kind: "url", url: r.url };
  if (r.runId) return { kind: "run", runId: r.runId };
  return { kind: "agent", botKey: r.botKey };
}
