// An open choice ask. A plain message while one is open may make the agent
// drop it, so the composer and the launcher say so. They never block the send.
import { InterruptKind, InterruptState, type GetRunResponse, type GetSnapshotResponse, type Interrupt } from "../gen/semper/v1/semper_pb";
import { useRunMessages, useSnapshot } from "./data";

const OPEN = new Set([InterruptState.OPEN, InterruptState.RESOLVING, InterruptState.SNOOZED]);

/** The runs of an agent's open asks. The interrupt says it is open; its run's messages say what kind it is. */
export function choiceRunIds(snap: GetSnapshotResponse | undefined, botKey: string): string[] {
  if (!snap || !botKey) return [];
  return snap.interrupts.filter((i) => i.botKey === botKey && i.kind === InterruptKind.APPROVAL && OPEN.has(i.state) && i.runId).map((i) => i.runId);
}

/** True when one of these runs ends on a choice: its newest ask is a choice. */
export function hasOpenChoice(runs: readonly (GetRunResponse | undefined)[]): boolean {
  return runs.some((r) => r?.messages.filter((m) => m.approval).at(-1)?.approval?.approvalKind === "choice");
}

/** The agent's open choice ask, from the snapshot's asks (Interrupt.ask). */
export function openChoiceAsk(snap: GetSnapshotResponse | undefined, botKey: string): Interrupt | undefined {
  return snap?.interrupts.find(
    (i) => i.botKey === botKey && i.kind === InterruptKind.APPROVAL && OPEN.has(i.state) && i.ask?.kind === "choice" && !i.ask.answeredValue && !i.ask.skipped,
  );
}

/**
 * While the agent waits on a choice: true, with its interrupt when the daemon
 * sends asks. An older daemon sends none, so the run's messages say it instead.
 */
export function useOpenChoice(botKey: string): { open: boolean; interrupt: Interrupt | undefined } {
  const snap = useSnapshot();
  const interrupt = openChoiceAsk(snap.data, botKey);
  const withoutAsks = snap.data?.interrupts.filter((i) => !i.ask) ?? [];
  const runs = useRunMessages(interrupt ? [] : choiceRunIds(snap.data ? { ...snap.data, interrupts: withoutAsks } : undefined, botKey));
  return { open: interrupt !== undefined || hasOpenChoice(runs), interrupt };
}
