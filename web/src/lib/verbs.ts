// The verbs that act on an agent beyond sending and answering: Stop, a
// rating, Run now, Pause or Resume on a routine, the receipt skill's install
// (DECISIONS 077 to 079, 089). Each waits out the Undo window in this tab,
// goes to the daemon once with its own client_request_id, then follows
// action.* events. Pure: the provider is in lib/acting.tsx.
import { ActionState, type ActionStatus, type Verb } from "../gen/semper/v1/semper_pb";

export type VerbPhase = "holding" | "queued" | "delivered" | "rejected" | "unknown";

/**
 * A verb's own lines, when the caller knows them best (a routine's depend on
 * which action was clicked): what went, what a refusal starts with, and what
 * to add once the provider took it.
 */
export interface VerbWords {
  sent: string;
  refused: string;
  took?: string;
}

export interface LocalVerb {
  /** What it is about, one per thing: "stop:<botKey>", "rate:<runId>", "routine:<botKey>:<id>" (one action at a time per routine). */
  key: string;
  verb: Verb;
  /** For the hold line: "Stopping", "Rating it good". */
  doing: string;
  clientRequestId: string;
  phase: VerbPhase;
  /** When the phase last changed. */
  at: Date;
  /** While holding: when it goes out. */
  sendAt?: Date;
  error: string;
  /** What the provider said, e.g. "Nothing was running." */
  note: string;
  /** Its own lines, over the component's. */
  words?: VerbWords;
}

export type VerbAction =
  | { type: "start"; verb: LocalVerb }
  | { type: "release"; key: string; at: Date }
  | { type: "undo"; key: string }
  | { type: "status"; status: ActionStatus; at: Date }
  /** The call failed. `definite`: the daemon refused it; otherwise nobody knows if it was recorded. */
  | { type: "failed"; key: string; error: string; definite: boolean; at: Date }
  | { type: "clear"; key: string };

function phaseOf(state: ActionState): VerbPhase | undefined {
  switch (state) {
    case ActionState.QUEUED:
      return "queued";
    case ActionState.DELIVERED:
    case ActionState.CONFIRMED:
      return "delivered";
    case ActionState.REJECTED:
      return "rejected";
    case ActionState.UNKNOWN:
      return "unknown";
    default:
      return undefined;
  }
}

// Events can arrive out of order; a verb never steps back.
const ORDER: Record<VerbPhase, number> = { holding: 0, queued: 1, delivered: 2, rejected: 2, unknown: 2 };

export function verbsReducer(list: readonly LocalVerb[], action: VerbAction): LocalVerb[] {
  switch (action.type) {
    case "start":
      // One verb per thing: a new one replaces a settled one.
      return [...list.filter((v) => v.key !== action.verb.key), action.verb];
    case "release":
      return list.map((v) => (v.key === action.key && v.phase === "holding" ? { ...v, phase: "queued", sendAt: undefined, at: action.at } : v));
    case "undo":
      return list.filter((v) => !(v.key === action.key && v.phase === "holding"));
    case "clear":
      return list.filter((v) => v.key !== action.key);
    case "status": {
      const s = action.status;
      const next = phaseOf(s.state);
      if (!next || !s.clientRequestId) return [...list];
      return list.map((v) => {
        if (v.clientRequestId !== s.clientRequestId || v.phase === "holding" || ORDER[next] < ORDER[v.phase]) return v;
        if (next === v.phase && s.note === "" && s.error === "") return v;
        return { ...v, phase: next, error: next === "rejected" ? s.error : "", note: s.note || v.note, at: action.at };
      });
    }
    case "failed":
      return list.map((v) =>
        v.key === action.key && v.phase !== "delivered" ? { ...v, phase: action.definite ? "rejected" : "unknown", error: action.error, at: action.at } : v,
      );
  }
}

/** The verb about a thing, if any. */
export function verbFor(list: readonly LocalVerb[], key: string): LocalVerb | undefined {
  return list.findLast((v) => v.key === key);
}

function clean(text: string): string {
  return text.trim().replace(/\.$/, "");
}

/**
 * One line for a verb on its way or done, past tense only for what Semper saw
 * (DESIGN 9): "Stop sent. Waiting for Claude.", "Not stopped: ...".
 */
export function verbLine(v: LocalVerb, sent: string, refused: string, provider: string): string {
  const words = v.words ?? { sent, refused };
  switch (v.phase) {
    case "holding":
      return "";
    case "queued":
      return `${words.sent} Waiting for ${provider}.`;
    case "delivered":
      return [`${provider} took it.`, v.note, words.took].filter(Boolean).join(" ");
    case "rejected":
      return `${words.refused}: ${clean(v.error) || `${provider} refused it`}.`;
    case "unknown":
      return `Semper could not confirm it. Check in ${provider} before trying again.`;
  }
}

/** What Semper can do for a provider's agents now (ProviderStatus.verbs), from the snapshot. */
export function providerVerbs(providers: readonly { provider: string; verbs: Verb[] }[] | undefined, provider: string): readonly Verb[] {
  return providers?.find((p) => p.provider === provider)?.verbs ?? [];
}

/** How long a settled verb's line stays, in ms. */
export const VERB_SHOWN_MS = 10_000;

/** Whether a verb's line still shows: while it waits, after a problem, or for a few seconds after it landed. */
export function verbShown(v: LocalVerb | undefined, now: Date): boolean {
  if (!v) return false;
  if (v.phase === "rejected" || v.phase === "unknown" || v.phase === "holding" || v.phase === "queued") return true;
  return now.getTime() - v.at.getTime() < VERB_SHOWN_MS;
}

/** Seconds left before a held verb goes, at least 1. */
export function secondsLeft(v: LocalVerb, now: Date): number {
  return v.sendAt ? Math.max(1, Math.ceil((v.sendAt.getTime() - now.getTime()) / 1000)) : 0;
}
