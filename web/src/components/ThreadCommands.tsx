// What a thread's box does besides sending (DECISIONS 211): "@" sends the
// message to other agents instead, through New chat's sends; /stop and /run
// act on this agent through the same verbs as its top bar's Stop and its
// Details' Run now, held for the same Undo window; /note pins a note, /ask
// asks Semper about it, and /suggest asks the agent to suggest tasks (DECISIONS 260). The slash menu lists what the box can do, a command
// the provider cannot do shown off with why.
import { useMemo } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { BotHealth, InterruptKind, RoutineAction, RunState, Verb, type Attachment, type Bot, type Note, type Run } from "../gen/semper/v1/semper_pb";
import { useActing, useVerb } from "../lib/acting";
import type { Citation } from "../lib/citations";
import { queryKeys, useAskModel, useAskSemper, useModelAsk, useSemper, useSendStopped, useSnapshot } from "../lib/data";
import { suggestCost, suggestPrompt } from "../lib/suggest";
import { DO_JOB, SEMPER_PROVIDER } from "../lib/bots";
import { waiting } from "../lib/interrupts";
import { launchTargets, type LaunchTarget } from "../lib/launcher";
import { withNotes } from "../lib/notes";
import { useNotesFor } from "../lib/pinned";
import { providerName } from "../lib/proto";
import { useLauncherSends } from "../lib/sends";
import { routineDoing, routineVerbKey, routineWords } from "../lib/routines";
import type { BoxFacts, BoxRoutine, MenuCommand } from "../lib/threadBox";
import { useHeldPin } from "./NoteHold";
import { Holding, Settled, useProviderVerbs } from "./Verbs";

/** What a forwarded message carries: the words as typed, and as they go with the quotes. */
export interface Forward {
  /** What Undo puts back. */
  typed: string;
  /** The quotes, then the words. */
  text: string;
  citations: readonly Citation[];
  attachments: readonly Attachment[];
}

export interface BoxCommands {
  facts: BoxFacts;
  /** Stops the agent's turn after the hold: the top bar's Stop. Returns the verb's key. */
  stop: () => string;
  /** Runs a routine now after the hold: Details' Run now. Returns the verb's key. */
  run: (r: BoxRoutine) => string;
  /** Every agent "@" can offer: New chat's list. */
  targets: readonly LaunchTarget[];
  /** The Undo window, in ms. */
  holdMs: number;
  /** Sends the message to these agents instead, each with its own pinned notes, then opens where it went. */
  forward: (to: readonly string[], f: Forward) => void;
  /** Pins a note for this agent after the hold: New chat's /note. */
  pin: ReturnType<typeof useHeldPin>;
  /** Ask Semper about this agent: its rules, or the model the person set up. */
  ask: { rules: ReturnType<typeof useAskSemper>; model: ReturnType<typeof useModelAsk>; modelOn: boolean };
  /**
   * Suggest tasks (DECISIONS 260): Semper's fixed words to this agent, with
   * its pinned notes, held for the Undo window.
   */
  suggest: () => void;
  /** A bot made in Semper that ran before and asks nothing: does its job once, now. Its first time is the page's own button (NewOwnBot). */
  doJob?: () => void;
}

/** The verb key a thread's Stop holds under, shared with the top bar's Stop. */
export function stopVerbKey(botKey: string): string {
  return `stop:${botKey}`;
}

/** This agent's commands and what it can do now. `last`: its newest run, the one Stop ends. */
export function useBoxCommands(bot: Bot, last: Run | undefined): BoxCommands {
  const verbs = useProviderVerbs(bot.provider);
  const { data } = useSemper();
  const acting = useActing();
  const queryClient = useQueryClient();
  const snap = useSnapshot();
  const navigate = useNavigate();
  const sends = useLauncherSends();
  const notesFor = useNotesFor();
  const pin = useHeldPin(sends.holdMs);
  const askModel = useAskModel();
  const rules = useAskSemper(bot.botKey);
  const model = useModelAsk(bot.botKey);
  const targets = useMemo(() => (snap.data ? launchTargets(snap.data) : []), [snap.data]);
  const provider = providerName(bot.provider);
  const stopped = useSendStopped()(bot.provider);
  const facts = useMemo<BoxFacts>(
    () => ({
      name: bot.name,
      provider,
      canStop: verbs.includes(Verb.STOP) && !bot.isGroup && !bot.gone,
      working: bot.running || bot.health === BotHealth.WORKING,
      needsYou: bot.health === BotHealth.NEEDS_YOU || (snap.data ? waiting(snap.data).some((i) => i.botKey === bot.botKey) : false),
      routines: bot.isGroup
        ? []
        : bot.routines.map((r) => ({
            id: r.id,
            name: r.name,
            runnable: r.actions.includes(RoutineAction.RUN_NOW),
            why: r.cannotStart || `Semper cannot run ${r.name}. Run it in ${provider}.`,
          })),
      suggestWhy: stopped ?? "",
      suggestCost: suggestCost(bot.name, bot.route || undefined),
    }),
    [bot, verbs, provider, stopped, snap.data],
  );
  const refresh = () => void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
  const stop = () => {
    const key = stopVerbKey(bot.botKey);
    const runId = last && last.state === RunState.RUNNING ? last.id : "";
    acting.start(key, Verb.STOP, "Stopping", (id) => data.stopRun({ botKey: bot.botKey, runId, clientRequestId: id }).then((r) => r.status), refresh);
    return key;
  };
  const run = (r: BoxRoutine) => {
    const key = routineVerbKey(bot.botKey, r.id);
    acting.start(
      key,
      Verb.ROUTINE,
      routineDoing(RoutineAction.RUN_NOW, r.name),
      (id) => data.actOnRoutine({ botKey: bot.botKey, routineId: r.id, action: RoutineAction.RUN_NOW, clientRequestId: id }).then((x) => x.status),
      refresh,
      routineWords(RoutineAction.RUN_NOW, r.name, bot.provider),
    );
    return key;
  };
  const forward = (to: readonly string[], f: Forward) => {
    const files = f.attachments.length > 0 ? { attachments: f.attachments } : {};
    const quotes = f.citations.length > 0 ? { citations: f.citations } : {};
    if (to.length === 1) {
      const k = to[0]!;
      const theirs = notesFor(k);
      const noteIds = theirs.length > 0 ? { noteIds: theirs.map((n: Note) => n.id) } : {};
      sends.send(k, withNotes(theirs, f.text), undefined, { draftText: f.typed, ...noteIds, ...quotes, ...files });
      void navigate({ to: "/agent/$botKey", params: { botKey: k } });
      return;
    }
    const perAgent = Object.fromEntries(
      to.map((k) => {
        const theirs = notesFor(k);
        return [k, { text: withNotes(theirs, f.text), noteIds: theirs.map((n) => n.id) }];
      }),
    );
    // Undo puts the words back in this box, where they were written.
    const batch = sends.sendMany(to, f.text, bot.botKey, { perAgent, draftText: f.typed, ...quotes, ...files });
    void navigate({ to: "/sent/$batchId", params: { batchId: batch.id } });
  };
  const suggest = () => {
    const words = suggestPrompt(bot.provider);
    const theirs = notesFor(bot.botKey);
    const noteIds = theirs.length > 0 ? { noteIds: theirs.map((n: Note) => n.id) } : {};
    sends.send(bot.botKey, withNotes(theirs, words), undefined, { suggest: true, draftText: words, ...noteIds });
  };
  const asks = snap.data ? waiting(snap.data).some((i) => i.botKey === bot.botKey && (i.kind === InterruptKind.QUESTION || i.kind === InterruptKind.APPROVAL)) : false;
  const doJob = bot.provider === SEMPER_PROVIDER && last && !asks ? () => sends.send(bot.botKey, DO_JOB) : undefined;
  return { facts, stop, run, targets, holdMs: sends.holdMs, forward, pin, ask: { rules, model, modelOn: (askModel.data?.where ?? "") !== "" }, suggest, doJob };
}

/** A command the box started, held or settled, under the box: the same line the top bar and Details show. */
export function CommandHold({ verbKey, what, provider }: { verbKey: string; what: string; provider: string }) {
  const acting = useActing();
  const v = useVerb(verbKey);
  if (!v) return null;
  return (
    <div className="composer-hint box-command">
      {v.phase === "holding" ? (
        <Holding v={v} what={what} onUndo={() => acting.undo(verbKey)} />
      ) : (
        <Settled v={v} sent="Stop sent." refused="Not stopped" provider={provider} />
      )}
    </div>
  );
}

/** The slash menu: each command and what it does; one the agent cannot do is off, with why. */
export function SlashMenu({ id, rows, current, onActive, onPick }: { id: string; rows: readonly MenuCommand[]; current: number; onActive: (i: number) => void; onPick: (row: MenuCommand) => void }) {
  return (
    <ul className="picker-list slash-list" id={id} role="listbox" aria-label="Commands">
      {rows.map((r, i) => (
        <li
          key={r.label}
          id={`${id}-${i}`}
          role="option"
          className="picker-option slash-option"
          aria-selected={i === current}
          aria-disabled={r.enabled ? undefined : true}
          onMouseEnter={() => r.enabled && onActive(i)}
          onMouseDown={(e) => {
            // Keep the focus in the box.
            e.preventDefault();
            if (r.enabled) onPick(r);
          }}
        >
          <span className="picker-name">{r.label}</span>
          <span className="picker-note slash-what">{r.enabled ? r.what : r.why}</span>
        </li>
      ))}
    </ul>
  );
}
