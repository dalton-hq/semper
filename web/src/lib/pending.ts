// Messages you sent from Semper that the thread does not show yet. Pure: the
// reducer behind lib/sends.tsx, and the rule that hides a send once the real
// message is in the thread. A typed message waits a few seconds first, with
// Undo (DECISIONS 041): nothing reaches the daemon until it is released.
import { MessageRole, SendState, type Attachment, type Message, type SendStatus } from "../gen/semper/v1/semper_pb";
import type { Citation } from "./citations";
import type { ReplyTo } from "./replies";
import { fromAgent } from "./groupchat";
import { toMs } from "./proto";

/** "held": an agent that reports to Semper gets it when it checks in (DECISIONS 175). */
export type SendPhase = "holding" | "sending" | "sent" | "held" | "unknown" | "failed";

/** How long a typed message waits, with Undo, before it is sent (DECISIONS 041). */
export const SEND_HOLD_MS = 5_000;

export interface PendingSend {
  /** Local key, the same across retries. */
  key: string;
  botKey: string;
  /** The agent's chat it is for (DECISIONS 334). Unset: the agent, in no chat in particular. */
  chatId?: string;
  text: string;
  /** When you last sent it. */
  at: Date;
  /** While holding: when it goes out. */
  sendAt?: Date;
  /** Sends made together (the launcher, to several agents) share one hold and one Undo. */
  batch?: string;
  /** Where Undo puts the text back: the agent's composer by default, or the launcher's. */
  draftKey?: string;
  /** The ask or message this answers (SendPrompt.reply_to_entry_id). */
  replyToEntryId?: string;
  /** The message the composer replied to, linked or quoted: Undo aims the composer at it again, and the bubble names it (DECISIONS 193). */
  replyTo?: ReplyTo;
  /** The run the send landed in, once the daemon has seen it (send events, DECISIONS 034). */
  runId?: string;
  /** The saved group the send went to, if any. */
  groupId?: string;
  /** What Undo puts back when it differs from the text sent: the message without the notes above it. */
  draftText?: string;
  /** Pinned notes the text carries above the message (DECISIONS 110). */
  noteIds?: string[];
  /** Files the message carries, each kept by the daemon (DECISIONS 133). */
  attachments?: Attachment[];
  /** Words cited from the thread, quoted in the text: Undo puts them back as chips (DECISIONS 155). */
  citations?: Citation[];
  /** Suggest tasks (DECISIONS 260). */
  suggest?: boolean;
  /** The suggestion this send starts. */
  suggestionId?: string;
  /** Send back: the run whose report this is (DECISIONS 308). */
  backRunId?: string;
  clientRequestId: string;
  phase: SendPhase;
  /** What went wrong, in a sentence, when it failed. */
  error: string;
  /**
   * A refused send needs a new request id to try again: the daemon returns the
   * first answer for an id it has seen. A send whose answer was lost keeps its
   * id, so a retry can never deliver it twice.
   */
  retryWithNewId: boolean;
}

export type SendAction =
  | { type: "start"; send: PendingSend }
  | { type: "release"; key: string }
  | { type: "answer"; clientRequestId: string; state: SendState; error: string }
  | { type: "lost"; clientRequestId: string; error: string }
  | { type: "retry"; key: string; clientRequestId: string; at: Date }
  | { type: "status"; status: SendStatus }
  | { type: "discard"; key: string }
  | { type: "landed"; keys: readonly string[] };

function answered(p: PendingSend, state: SendState, error: string): PendingSend {
  // WatchEvents can deliver a result before SendPrompt answers, or after
  // its reply was lost. Only pickup can move a held send on to accepted.
  if (p.phase === "sent" || p.phase === "holding" || (p.phase === "failed" && p.retryWithNewId)) return p;
  if ((p.phase === "held" || p.phase === "unknown") && state !== SendState.ACCEPTED) return p;
  switch (state) {
    case SendState.ACCEPTED:
      return { ...p, phase: "sent", error: "" };
    case SendState.HELD:
      return { ...p, phase: "held", error: "" };
    case SendState.REJECTED:
      return { ...p, phase: "failed", error: error.trim() || "The agent did not take it.", retryWithNewId: true };
    case SendState.UNKNOWN:
      // The outbox has finished checking. A retry could send a second copy.
      return { ...p, phase: "unknown", error };
    default:
      // Queued is only an acknowledgement. Keep any result we already have.
      return p;
  }
}

export function sendsReducer(list: readonly PendingSend[], action: SendAction): PendingSend[] {
  switch (action.type) {
    case "start":
      return [...list, action.send];
    case "release":
      return list.map((p) => (p.key === action.key && p.phase === "holding" ? { ...p, phase: "sending", sendAt: undefined } : p));
    case "answer":
      return list.map((p) => (p.clientRequestId === action.clientRequestId ? answered(p, action.state, action.error) : p));
    case "lost":
      return list.map((p) =>
        p.clientRequestId === action.clientRequestId && p.phase === "sending" ? { ...p, phase: "failed", error: action.error, retryWithNewId: false } : p,
      );
    case "retry":
      return list.map((p) =>
        p.key === action.key && p.phase === "failed"
          ? {
              ...p,
              phase: "sending",
              error: "",
              retryWithNewId: false,
              clientRequestId: action.clientRequestId,
              runId: action.clientRequestId === p.clientRequestId ? p.runId : undefined,
              at: action.at,
            }
          : p,
      );
    case "status": {
      const s = action.status;
      return list.map((p) => {
        if (p.clientRequestId !== s.clientRequestId || p.phase === "holding") return p;
        const next = answered(p, s.state, s.error);
        return s.runId && s.runId !== next.runId ? { ...next, runId: s.runId } : next;
      });
    }
    case "discard":
      return list.filter((p) => p.key !== action.key);
    case "landed": {
      const keys = new Set(action.keys);
      return list.filter((p) => !keys.has(p.key));
    }
  }
}

// Messages can carry a time from the provider that is a little behind ours.
const SKEW_MS = 2 * 60_000;

/**
 * True when the thread already shows this send: a message from you with the
 * same text, no older than the send, and the same files when it names them.
 * Messages carry no request id, so the text, the files and the time are what
 * tie them together.
 */
export function hasLanded(p: PendingSend, messages: readonly Message[]): boolean {
  if (p.phase === "failed" || p.phase === "holding") return false;
  const text = p.text.trim();
  const from = p.at.getTime() - SKEW_MS;
  const files = (p.attachments ?? []).map((a) => a.id).join(",");
  return messages.some(
    (m) =>
      m.role === MessageRole.USER &&
      !fromAgent(m) &&
      m.text.trim() === text &&
      (toMs(m.at) ?? from) >= from &&
      (files === "" || m.attachments.length === 0 || m.attachments.map((a) => a.id).join(",") === files),
  );
}

/** The words under a send. */
export function sendWords(p: PendingSend, now: Date = p.at): string {
  switch (p.phase) {
    case "holding":
      return `Sending in ${holdLeft(p, now)} s`;
    case "sending":
      return "Sending";
    case "sent":
      return "Sent";
    case "held":
      return "Waits in Semper";
    case "unknown":
      return "Semper could not confirm the send. Look at the thread before sending it again.";
    case "failed": {
      const why = p.error.trim().replace(/\.$/, "");
      if (p.retryWithNewId) return `Not sent: ${why}.`;
      // The answer was lost: it may or may not have arrived.
      return `Semper did not answer${why ? ` (${why})` : ""}. Retry is safe: it never sends twice.`;
    }
  }
}

/** Whole seconds until a held message goes out, at least 1 while it waits. */
export function holdLeft(p: PendingSend, now: Date): number {
  if (!p.sendAt) return 0;
  return Math.max(1, Math.ceil((p.sendAt.getTime() - now.getTime()) / 1000));
}

/**
 * True for a send that shows in this place: an agent with one thread
 * (`chatId` undefined), one of its chats, or "" for its page, where words for
 * no chat in particular are (DECISIONS 334).
 */
export function isHere(p: PendingSend, botKey: string, chatId: string | undefined): boolean {
  return p.botKey === botKey && (chatId === undefined || (p.chatId ?? "") === chatId);
}

/** The newest message to this agent, or in this chat of it, that is still holding: what Escape takes back. */
export function latestHolding(list: readonly PendingSend[], botKey: string, chatId?: string): PendingSend | undefined {
  const mine = list.filter((p) => isHere(p, botKey, chatId));
  const last = mine.at(-1);
  return last?.phase === "holding" ? last : undefined;
}
