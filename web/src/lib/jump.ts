// The jump box's extras (DESIGN 7.7): "@agent message", answering an agent's
// open ask, and a new deadline. Pure helpers, and the one store that asks an
// agent's screen to open its deadline form.
import { useSyncExternalStore } from "react";
import { AskAction, InterruptState, type Interrupt } from "../gen/semper/v1/semper_pb";
import type { Choice } from "./answers";
import { approvalDetails } from "./askDetails";
import { approveLabel } from "./asks";

/** "@blog draft the post": who, and what to send. Undefined when the query is not a mention. */
export function parseMention(query: string): { name: string; text: string } | undefined {
  const m = /^@(\S*)\s*([\s\S]*)$/.exec(query.trimStart());
  return m ? { name: m[1]!, text: m[2]!.trim() } : undefined;
}

export interface AskChoice {
  label: string;
  choice: Choice;
}

/**
 * The answers Semper can give an open ask from here: its options, approve
 * once (Allow this time on a connect request, as the card says) and deny, and
 * skip, as far as the ask's actions allow. Never a draft's Send: a draft goes
 * only as the person saw it, on its card. Never one option of
 * a choice with several picks or steps: those are answered on their card
 * (DECISIONS 097). Never Approve when there is more to read than the question:
 * that is on the card too (DECISIONS 347). None while an answer is on its way, or when the ask is snoozed.
 */
export function askChoices(it: Interrupt, agent: string): AskChoice[] {
  const ask = it.ask;
  if (!ask || it.state !== InterruptState.OPEN || it.pending) return [];
  const out: AskChoice[] = [];
  if (ask.actions.includes(AskAction.CHOOSE) && !ask.multiSelect && ask.steps.length === 0) {
    for (const o of ask.options) out.push({ label: `Answer ${agent}: ${o.label}`, choice: { action: AskAction.CHOOSE, values: [o.value], label: o.label } });
  }
  if (ask.actions.includes(AskAction.APPROVE) && approvalDetails(ask).length === 0) {
    const approve = approveLabel(ask.kind);
    out.push({ label: `Answer ${agent}: ${approve}`, choice: { action: AskAction.APPROVE, values: [], label: approve } });
  }
  if (ask.actions.includes(AskAction.DENY)) out.push({ label: `Answer ${agent}: Deny`, choice: { action: AskAction.DENY, values: [], label: "Deny" } });
  if (ask.actions.includes(AskAction.SKIP) && out.length > 0) out.push({ label: `Skip ${agent}'s question`, choice: { action: AskAction.SKIP, values: [], label: "" } });
  return out;
}

// Which agent's screen should open its deadline form, with a count so the
// same request twice still opens it again.
let request: { botKey: string; seq: number } | undefined;
let seq = 0;
const listeners = new Set<() => void>();

/** Asks the agent's screen to open Details with the add-a-deadline form. */
export function requestNewDeadline(botKey: string): void {
  seq += 1;
  request = { botKey, seq };
  for (const l of [...listeners]) l();
}

/** The open request for this agent, as a number that changes with each request; 0 when none. */
export function useNewDeadlineRequest(botKey: string): number {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => (request?.botKey === botKey ? request.seq : 0),
    () => 0,
  );
}

/** Marks a request handled. */
export function clearNewDeadline(): void {
  request = undefined;
  for (const l of [...listeners]) l();
}
