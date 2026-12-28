// Ask Semper with a model (DECISIONS 159): the copy of the setup sheet, and
// the state of one question as its stream comes in. Pure: the hooks in
// lib/data.tsx and the components hold the rest.
import { InstalledAgentState, type AskSemperStreamResponse, type InstalledAgent, type LocalModel, type LocalModelServer, type ModelAnswer } from "../gen/semper/v1/semper_pb";

export type Where = "anthropic" | "local" | "codex";

export const ANTHROPIC_HOST = "api.anthropic.com";

/** The demo has no model and no key: the daemon's words for it (cli.demoNoModel). */
export const DEMO_NO_MODEL =
  "The demo has no model. In your own Semper, set one up in Settings, Ask Semper, and it answers here in words, from what Semper has read.";

/** What leaves this computer while no model is set up: nothing. */
export const RULES_SEND_NOTHING = "Nothing leaves this computer: Semper answers from its own data by rules.";
export const DEFAULT_LOCAL_URL = "http://127.0.0.1:11434/v1";

/** The Claude models Semper offers: the better answers, and the cheap one. */
export const CLAUDE_MODELS = [
  { model: "claude-sonnet-5-5", label: "Claude Sonnet 5.5", note: "Better answers." },
  { model: "claude-haiku-5-5", label: "Claude Haiku 5.5", note: "Cheaper and faster." },
] as const;

/** Where a local address points, as the sheet names it: "127.0.0.1:11434/v1". */
export function localHost(url: string): string {
  return url.trim().replace(/^https?:\/\//i, "").replace(/\/+$/, "");
}

/** True when the address is on this computer, as the daemon checks it (DECISIONS 059). */
export function onThisComputer(url: string): boolean {
  const m = /^https?:\/\/(\[::1\]|127(?:\.\d{1,3}){3}|localhost)(?::\d{1,5})?(?:\/[^?#]*)?$/i.exec(url.trim());
  return m !== null;
}

/** A model a server on this computer has, to pick in one click (DECISIONS 363). */
export interface LocalChoice {
  /** The option's value: a server's address and its name for the model. */
  key: string;
  server: LocalModelServer;
  model: LocalModel;
  /** "qwen3.5:9b, 6.6 GB", or "llama3:latest, cannot use tools". */
  label: string;
}

const serverName = (s: LocalModelServer) => s.name || "A model server";

/** What each server has, in the server's own order. */
export function localChoices(servers: readonly LocalModelServer[]): LocalChoice[] {
  return servers.flatMap((server) =>
    server.models.map((model) => ({
      key: `${server.baseUrl} ${model.name}`,
      server,
      model,
      label: model.name + (model.noTools ? ", cannot use tools" : model.sizeBytes > 0n ? `, ${gigabytes(model.sizeBytes)}` : ""),
    })),
  );
}

function gigabytes(n: bigint): string {
  return `${(Number(n) / 1e9).toFixed(1).replace(/\.0$/, "")} GB`;
}

/** Said before you choose: "Ollama runs here, with 8 models you can use. No key needed." Empty when there is nothing to use. */
export function localFound(servers: readonly LocalModelServer[]): string {
  const usable = localChoices(servers).filter((c) => !c.model.noTools);
  if (usable.length === 0) return "";
  const names = [...new Set(usable.map((c) => serverName(c.server)))];
  const who = names.length === 1 ? `${names[0]} runs` : `${names.slice(0, -1).join(", ")} and ${names.at(-1)} run`;
  return `${who} here, with ${usable.length} ${usable.length === 1 ? "model" : "models"} you can use. No key needed.`;
}

/** Below this, a job, its tools and what they return soon do not fit (the daemon then stops the bot, FailRoom). */
const LITTLE_ROOM = 16_000n;

/** When the server lets the model read only a little at once: how much, and how to change it. */
export function localRoom(c: LocalChoice, forBots: boolean): string {
  const room = c.model.roomTokens;
  if (room <= 0n || room >= LITTLE_ROOM) return "";
  const where = c.server.name ? `${c.server.name}'s` : "the model server's";
  return `${serverName(c.server)} lets it read ${Number(room).toLocaleString("en-US")} tokens at once, which is little for ${forBots ? "a bot" : "Ask Semper"}. Raise the context length in ${where} settings: 64,000 suits agents.`;
}

/** The Codex on this computer, as the sheet offers it (DECISIONS 395): first when it is ready, or on already; else last. */
export function codexFirst(codex: InstalledAgent | undefined, now: string): boolean {
  return now === "codex" || codex?.state === InstalledAgentState.READY;
}

export function codexLabel(codex: InstalledAgent | undefined): string {
  return codex?.state === InstalledAgentState.READY ? "Codex, signed in on this computer" : "Codex, on this computer";
}

/** It is here, and one step from working: said before you pick it. When it is not here, only once you do. */
export function codexNote(codex: InstalledAgent | undefined): string {
  return !codex || codex.state === InstalledAgentState.MISSING ? "" : codex.line;
}

/**
 * What leaves this computer with each question, in one sentence, for the
 * sheet before the first question. The same words as the daemon's
 * (askmodel.Setup.Sends).
 */
export function sendsLine(where: Where, localUrl: string): string {
  if (where === "anthropic") return `Your question and the messages and reports Semper finds for it, sent to ${ANTHROPIC_HOST}.`;
  if (where === "codex") return "Your question and the messages and reports Semper finds for it, sent to OpenAI by the Codex on this computer. It uses the account Codex is signed in with.";
  return `Nothing leaves this computer: your question and what Semper finds for it go to the model server at ${localHost(localUrl)}.`;
}

/** What leaves this computer when a bot of yours works (DECISIONS 340), in one sentence, for the sheet before the first bot. */
export function botSendsLine(where: Where, localUrl: string): string {
  if (where === "anthropic") return `Each bot's job, its notes, its chats with the files you attach, and what its tools return, sent to ${ANTHROPIC_HOST} while it works.`;
  if (where === "codex") return "Each bot's job, its notes, its chats with the files you attach, and what its tools return, sent to OpenAI by the Codex on this computer while it works.";
  return `Each bot's job, its notes, its chats with the files you attach, and what its tools return go to the model server at ${localHost(localUrl)}, on this computer.`;
}

/**
 * Said where the person moves their bots to another company's model
 * (DECISIONS 393): their chats go on with it, in words, and the files stay
 * where they were sent. Empty when nothing goes anywhere new.
 */
export function botsGoOn(from: string, to: Where): string {
  if (from === "" || from === to || to === "local") return "";
  const [who, company] = to === "codex" ? ["Codex", "OpenAI"] : ["Claude", "Anthropic"];
  const before = from === "local" ? "a model here" : from === "codex" ? "Codex" : "Claude";
  return `Your bots' chats go on with ${who}: what was said in them goes to ${company}, also what a bot wrote about your files. Files you sent to ${before} do not.`;
}

/** Said to someone whose bots search the web, which runs at Anthropic, when they move them away from Claude. */
export const WEB_NEEDS_CLAUDE = "Bots that use the web do without it: that runs at Anthropic.";

/**
 * The line under the box in Ask Semper with a model on: who answers, and
 * where the question goes. "Claude Sonnet 5.5 answers from what Semper has
 * seen, through api.anthropic.com. No agent is woken."
 */
export function askModelLine(m: { where: string; modelName: string; host: string }): string {
  const through = m.where === "local" ? "" : `, through ${m.host}`;
  return `${m.modelName} answers from what Semper has seen${through}. No agent is woken.`;
}

/** One question to the model, as its stream comes in. */
export interface ModelAsk {
  phase: "idle" | "asking" | "done" | "failed";
  /** The words asked. */
  question: string;
  /** What the model is reading now: "Searching messages and reports for "launch"…". */
  progress: string;
  /** The answer so far, while it is written. The answer replaces it. */
  draft: string;
  answer?: ModelAnswer;
  error?: string;
}

export const idleAsk: ModelAsk = { phase: "idle", question: "", progress: "", draft: "" };

export type ModelAskAction =
  | { type: "start"; question: string }
  | { type: "event"; event: AskSemperStreamResponse }
  | { type: "failed"; error: string }
  | { type: "reset" };

export function modelAskReducer(s: ModelAsk, a: ModelAskAction): ModelAsk {
  switch (a.type) {
    case "start":
      return { ...idleAsk, phase: "asking", question: a.question, progress: "Reading what Semper has…" };
    case "reset":
      return idleAsk;
    case "failed":
      return s.phase === "asking" ? { ...s, phase: "failed", error: a.error } : s;
    case "event": {
      if (s.phase !== "asking") return s;
      const ev = a.event.event;
      switch (ev.case) {
        case "progress":
          return { ...s, progress: ev.value };
        case "draft":
          return { ...s, draft: (ev.value.restart ? "" : s.draft) + ev.value.text, progress: ev.value.restart ? s.progress : "" };
        case "answer":
          return { ...s, phase: "done", progress: "", draft: "", answer: ev.value };
      }
      return s;
    }
  }
}
