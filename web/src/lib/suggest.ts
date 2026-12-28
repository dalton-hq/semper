// Suggested tasks (DECISIONS 260): Suggest tasks asks an agent what it could
// take on next, in words that never change, and the agent answers with
// semper_suggest or with lines Semper reads from its reply. Start sends the
// task back to it; nothing starts on its own. The words are the daemon's
// (internal/suggest): it checks a Suggest tasks send holds them. Pure.
import { SuggestAskState, SuggestionSource, SuggestionState, type Bot, type SuggestAsk, type Suggestion } from "../gen/semper/v1/semper_pb";
import { isReported } from "./official";

/** What Suggest tasks asks, the same words every time. */
export const SUGGEST_ASK =
  "Look at what we've been working on in this channel and suggest a few tasks you could take on next. Add them to Suggested.";
/** How an agent that calls Semper answers. */
export const TOOL_LINE = "Call semper_suggest with them.";
/** How an agent Semper messages answers: lines Semper reads. */
export const FORMAT_LINE = "Write each task on its own line as: Suggested: <title> - <why>";
/** Start's words begin with this. */
export const START_PREFIX = "Go ahead with this task: ";

/** True for an agent that answers with the semper_suggest tool: one that reports to Semper. */
export function usesSuggestTool(provider: string): boolean {
  return isReported(provider);
}

/** What Suggest tasks sends to an agent of this provider. */
export function suggestPrompt(provider: string): string {
  return `${SUGGEST_ASK}\n${usesSuggestTool(provider) ? TOOL_LINE : FORMAT_LINE}`;
}

/** What Start sends: "Go ahead with this task: <title>. <why>". */
export function startText(title: string, why: string): string {
  const t = title.trim();
  const w = why.trim();
  const stop = /[.!?]$/.test(t) ? "" : ".";
  return `${START_PREFIX}${t}${stop}${w ? ` ${w}` : ""}`;
}

/**
 * What asking costs, before anything goes. `route`: how words reach an agent
 * that reports to Semper (Bot.route).
 */
export function suggestCost(name: string, route: string | undefined): string {
  if (route === "pickup") return `Asks ${name} for ideas. It waits in Semper until ${name} checks in.`;
  if (route === "listening") return `Asks ${name} for ideas. It answers at once.`;
  if (route === "events") return `Asks ${name} for ideas. Semper wakes it: one run.`;
  return `Asks ${name} for ideas. Starts one run.`;
}

function ms(s: Suggestion, started: boolean): number {
  const t = started ? s.startedAt : s.at;
  return t ? Number(t.seconds) * 1000 + Math.floor(t.nanos / 1e6) : 0;
}

/** The open suggestions of these agents: the newest first, each answer's in the agent's order. */
export function openSuggestions(list: readonly Suggestion[], botKeys: readonly string[]): Suggestion[] {
  const keys = new Set(botKeys);
  return list.filter((s) => keys.has(s.botKey) && s.state === SuggestionState.OPEN).sort((a, b) => ms(b, false) - ms(a, false));
}

/** What a Suggested section shows: the open ones, then those started, the newest first. */
export function shownSuggestions(list: readonly Suggestion[], botKeys: readonly string[]): Suggestion[] {
  const keys = new Set(botKeys);
  const started = list.filter((s) => keys.has(s.botKey) && s.state === SuggestionState.STARTED).sort((a, b) => ms(b, true) - ms(a, true));
  return [...openSuggestions(list, botKeys), ...started];
}

/**
 * The agent a task is for (DECISIONS 307), among these: the one that goes by
 * the name the other agent gave, or has it as its id. Undefined when none or
 * several do: then the person picks.
 */
export function agentFor(s: Suggestion, bots: readonly Bot[]): Bot | undefined {
  const found = goBy(s.forAgent, bots.filter((b) => b.botKey !== s.botKey));
  return found.length === 1 ? found[0] : undefined;
}

/** Those that go by this name, else those that have it as their id. */
function goBy(name: string, bots: readonly Bot[]): Bot[] {
  const plain = (x: string) => x.trim().replace(/^@/, "").toLowerCase();
  const want = plain(name);
  if (want === "") return [];
  const named = bots.filter((b) => plain(b.name) === want);
  return named.length > 0 ? named : bots.filter((b) => plain(b.botKey.slice(b.botKey.indexOf(":") + 1)) === want);
}

/** Whether a task is for another agent. One that gives its own name means itself, unless another goes by it too. */
export function forAnother(s: Suggestion, bots: readonly Bot[]): boolean {
  if (s.forAgent === "") return false;
  const found = goBy(s.forAgent, bots);
  return found.length !== 1 || found[0]?.botKey !== s.botKey;
}

/** How many stay, and for how long. */
export function countLine(n: number): string {
  return n === 1 ? "1 suggestion. It stays until you start or dismiss it." : `${n} suggestions. Each stays until you start or dismiss it.`;
}

/** How Semper knows of it. */
export function sourceWords(s: Suggestion): string {
  return s.source === SuggestionSource.TOOL ? "Suggested through Semper's tool" : "Read from its reply";
}

/** What the newest Suggest tasks says, when the list does not: waiting, or an answer Semper could not read. */
export function askLine(ask: SuggestAsk | undefined, name: string): string {
  switch (ask?.state) {
    case SuggestAskState.OWN_WORDS:
      return `${name} answered in its own words. Read it in the thread.`;
    case SuggestAskState.ASKED:
      return `Asked ${name} for ideas. They show here when it answers.`;
    default:
      return "";
  }
}
