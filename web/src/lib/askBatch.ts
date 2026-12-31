// A run's asks answered together (DECISIONS 206). When one run has two or
// more open asks Semper can approve or deny, they can be reviewed in one card
// and answered at once, each exactly as shown. Choices, forms, drafts and
// secrets stay one at a time, and nothing is ever approved ahead. Pure.
import { ActionState, AskAction, InterruptKind, InterruptState, type Interrupt } from "../gen/semper/v1/semper_pb";
import type { LocalAnswer } from "./asks";

/** The most asks one review answers, as the daemon takes them. */
export const MAX_TOGETHER = 20;

/** An ask that can go with the others: Semper can approve or deny it, and nothing is typed. */
export function batchable(it: Interrupt): boolean {
  const actions = it.ask?.actions ?? [];
  return it.kind === InterruptKind.APPROVAL && actions.includes(AskAction.APPROVE) && actions.includes(AskAction.DENY);
}

/**
 * The asks of one run that can be answered together now, oldest first:
 * open, approve or deny, and with no answer of yours already on its way, or
 * that may have arrived: that one says so on a card of its own. Empty when
 * there are fewer than two.
 */
export function runBatch(interrupts: readonly Interrupt[], runId: string, mine: readonly LocalAnswer[]): Interrupt[] {
  if (!runId) return [];
  const busy = new Set(mine.filter((a) => a.phase === "queued" || a.phase === "delivered" || a.phase === "confirmed" || a.phase === "unknown").map((a) => a.interruptId));
  const free = (i: Interrupt) => i.state === InterruptState.OPEN && !i.pending && i.ask?.answeredBy?.state !== ActionState.UNKNOWN && !busy.has(i.id);
  const asks = interrupts.filter((i) => i.runId === runId && batchable(i) && free(i)).slice(0, MAX_TOGETHER);
  return asks.length >= 2 ? asks : [];
}

/** "Approve these 3" or "Deny these 3". */
export function batchButton(action: AskAction.APPROVE | AskAction.DENY, n: number): string {
  return `${action === AskAction.APPROVE ? "Approve" : "Deny"} these ${n}`;
}

const DETAIL_WORDS: Record<string, string> = {
  what: "What exactly",
  command: "Command",
  workingDirectory: "Folder",
  why: "Why",
  tool: "Tool",
  input: "Input",
  reason: "Reason",
  summary: "Summary",
  action: "Action",
  description: "Description",
  target: "Target",
  machineId: "Computer",
  surface: "Where",
  subagent: "Sub-agent",
};

/** A detail's name in words; one Semper does not know keeps its own. */
export function detailWords(key: string): string {
  return DETAIL_WORDS[key] ?? key;
}
