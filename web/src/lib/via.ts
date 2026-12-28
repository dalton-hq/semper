// Where a message came from: the surface the provider says it
// came through, as a quiet "via Telegram" on the message. Hermes reads every
// session of a profile into one thread, so a Telegram chat, a CLI session and
// a cron job sit side by side. Pure.
import { KeepGoingStepKind, MessageRole, type Message, type Run } from "../gen/semper/v1/semper_pb";

// The names people know for the surfaces Hermes lists (HERMES_API 4.3).
const NAMES: Record<string, string> = {
  telegram: "Telegram",
  discord: "Discord",
  slack: "Slack",
  signal: "Signal",
  whatsapp: "WhatsApp",
  matrix: "Matrix",
  email: "email",
  sms: "SMS",
  cron: "cron",
  cli: "CLI",
  tui: "the terminal",
  api_server: "API",
};

/** "via Telegram"; an unknown surface in plain words ("via bot room"); "" for none. */
export function viaWords(via: string): string {
  const raw = via.trim();
  if (!raw) return "";
  return `via ${NAMES[raw.toLowerCase()] ?? raw.replace(/[_-]+/g, " ")}`;
}

/**
 * True for the words a schedule sent an agent (DECISIONS 322): nobody typed
 * them, so they are not a bubble from you. A cron session's, or the first
 * message of a run a routine started.
 */
export function fromSchedule(m: Message, run: Run, first: boolean): boolean {
  if (m.role !== MessageRole.USER || m.hookId || m.keepGoing !== KeepGoingStepKind.UNSPECIFIED) return false;
  return m.via.trim().toLowerCase() === "cron" || (first && run.startedBy?.kind === "routine");
}

/**
 * The messages of one run that show their surface: the first message, and
 * each one whose surface changed since the last message that could show it.
 * Replies from the same surface say nothing more. Notes never show it.
 */
export function viaShown(messages: readonly Message[]): Set<string> {
  const out = new Set<string>();
  let last = "";
  for (const m of messages) {
    if (m.role !== MessageRole.USER && m.role !== MessageRole.BOT) continue;
    if (m.via && m.via !== last) out.add(m.entryId);
    last = m.via;
  }
  return out;
}
