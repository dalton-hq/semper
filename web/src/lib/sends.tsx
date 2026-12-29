// Sending a message to an agent (SendPrompt). Sends live above the routes, so
// a message that is still sending survives a trip to another thread. A typed
// message first waits with Undo (DECISIONS 041; Off, 3, 5 or 10 s in Settings); the wait goes on
// when you leave the thread, and nothing reaches the daemon before it ends.
import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { SendState, type Attachment, type SendStatus } from "../gen/semper/v1/semper_pb";
import { restoreFiles } from "./attachments";
import { restoreCitations, type Citation } from "./citations";
import { boxKeyOf } from "./chats";
import { readBatches, saveBatch, type SentBatch } from "./batch";
import { queryKeys, useSemper } from "./data";
import { restoreDraft } from "./drafts";
import { restoreReplyTo, type ReplyTo } from "./replies";
import { handoffsOf } from "./sendTo";
import { useHold } from "./hold";
import { useLeaving } from "./leaving";
import { rememberLastAgent } from "./launcher";
import { onTheWayKey } from "./notes";
import { isHere, latestHolding, sendsReducer, type PendingSend } from "./pending";
import { thisClient } from "./desktop";

interface SendsValue {
  all: readonly PendingSend[];
  /** Holds the message, then sends it; with an entry id, as a reply to that ask or message. */
  send: (botKey: string, text: string, replyToEntryId?: string, opts?: OneOptions) => void;
  /** Holds one message to several agents under one Undo, then sends one per agent. Returns the batch, kept in this browser. */
  sendMany: (botKeys: readonly string[], text: string, draftKey?: string, opts?: ManyOptions) => SentBatch;
  /** Messages sent to several agents from this browser in the last week, newest first. */
  batches: readonly SentBatch[];
  /** Sends a held message now. */
  sendNow: (key: string) => void;
  /** Takes back a held message, with the rest of its batch, and puts its text back where it was typed. */
  undo: (key: string) => void;
  retry: (key: string) => void;
  discard: (key: string) => void;
  landed: (keys: readonly string[]) => void;
  /** A send.* event from WatchEvents. */
  applyStatus: (status: SendStatus) => void;
  /** How long a typed message waits before it goes, in ms; 0 sends at once. */
  holdMs: number;
}

/** A send whose text carries pinned notes above the message (DECISIONS 110). */
export interface OneOptions {
  noteIds?: readonly string[];
  /** What Undo puts back: the message without the notes. */
  draftText?: string;
  /** Files the message carries, each kept by the daemon (DECISIONS 133). */
  attachments?: readonly Attachment[];
  /** Words cited from the thread, quoted in the text; Undo puts them back as chips (DECISIONS 155). */
  citations?: readonly Citation[];
  /** Where Undo puts the text back, when it was typed somewhere other than the agent's composer: an ask's own box (DECISIONS 167). */
  draftKey?: string;
  /** The message the composer replied to: Undo aims the composer at it again (DECISIONS 193). */
  replyTo?: ReplyTo;
  /** Suggest tasks: the agent is asked to suggest tasks, and Semper reads its answer (DECISIONS 260). Undo puts nothing in the box. */
  suggest?: boolean;
  /** Start: the send starts this suggestion. Undo puts nothing in the box. */
  suggestionId?: string;
  /** Send back: the run whose report goes (DECISIONS 308). Undo puts nothing in the box. */
  backRunId?: string;
  /** The agent's chat the message is for (DECISIONS 334). Unset: the agent, in no chat in particular. */
  chatId?: string;
}

/** A send to several agents: to a saved group, and each agent's own text when pinned notes make it differ. */
export interface ManyOptions {
  groupId?: string;
  /** What Undo puts back, when the text sent has more in it (the group's note, pinned notes). */
  draftText?: string;
  /** An agent's own text and the notes in it, when it differs from the shared text. */
  perAgent?: Readonly<Record<string, { text: string; noteIds: readonly string[] }>>;
  /** Files every agent gets with the message (DECISIONS 133). */
  attachments?: readonly Attachment[];
  /** The citations quoted in the text, for Undo. */
  citations?: readonly Citation[];
  /** Suggest tasks to every agent (DECISIONS 260). */
  suggest?: boolean;
}

const SendsContext = createContext<SendsValue | null>(null);

// The daemon refuses with these before it queues anything: the send did not
// go, and a retry needs a new request id. Any other error may have come after
// the send was queued, so it counts as lost.
const refusals = new Set([Code.InvalidArgument, Code.NotFound, Code.FailedPrecondition, Code.PermissionDenied]);

function refused(e: unknown): boolean {
  return e instanceof ConnectError && refusals.has(e.code);
}

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

function randomId(): string {
  return crypto.randomUUID();
}

function systemClock(): Date {
  return new Date();
}

interface Props {
  children: ReactNode;
  /** Request ids; tests pass a counter. */
  newId?: () => string;
  /** The clock; tests pass a fixed time. */
  clock?: () => Date;
  /** How long a typed message waits; 0 sends at once. Settings decides when unset. */
  holdMs?: number;
}

/** A hold is the batch, or the send alone: one timer, one Undo. */
function holdOf(p: PendingSend): string {
  return p.batch ?? p.key;
}

export function SendsProvider({ children, newId = randomId, clock = systemClock, holdMs: fixedHold }: Props) {
  const { data } = useSemper();
  const storedHold = useHold();
  const holdMs = fixedHold ?? storedHold;
  const queryClient = useQueryClient();
  const [all, dispatch] = useReducer(sendsReducer, []);
  const [batches, setBatches] = useState(() => readBatches(clock()));
  const current = useRef(all);
  current.current = all;
  // Only released messages belong in the browser's history.
  const heldBatches = useRef(new Map<string, SentBatch>());
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>());

  const attempt = useCallback(
    async (p: PendingSend) => {
      const handoffs = handoffsOf(p.citations ?? []).filter((h) => h.botKey !== p.botKey);
      try {
        const res = await data.sendPrompt({
          botKey: p.botKey,
          text: p.text,
          clientRequestId: p.clientRequestId,
          replyToEntryId: p.replyToEntryId ?? "",
          // Sends made together carry one batch id, so the daemon keeps them together.
          batchId: p.batch ?? "",
          groupId: p.groupId ?? "",
          noteIds: p.noteIds ?? [],
          attachments: p.attachments ?? [],
          // Where its quotes came from, handed over from other agents (DECISIONS 210). Never from the agent it goes to.
          handoffs,
          suggest: p.suggest ?? false,
          suggestionId: p.suggestionId ?? "",
          chatId: p.chatId ?? "",
          client: thisClient(),
        });
        dispatch({ type: "answer", clientRequestId: p.clientRequestId, state: res.state, error: res.error });
        if (res.state !== SendState.REJECTED) {
          // The live stream also says so; this keeps the thread fresh without it.
          void queryClient.invalidateQueries({ queryKey: queryKeys.runs(p.botKey) });
          void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll });
          // The runs the words came from say where they went.
          for (const h of handoffs) if (h.runId) void queryClient.invalidateQueries({ queryKey: queryKeys.run(h.runId) });
        }
      } catch (e) {
        if (refused(e)) dispatch({ type: "answer", clientRequestId: p.clientRequestId, state: SendState.REJECTED, error: reason(e) });
        else dispatch({ type: "lost", clientRequestId: p.clientRequestId, error: reason(e) });
      }
    },
    [data, queryClient],
  );

  const release = useCallback(
    (key: string) => {
      const first = current.current.find((x) => x.key === key);
      if (!first) return;
      const hold = holdOf(first);
      const t = timers.current.get(hold);
      if (t) clearTimeout(t);
      timers.current.delete(hold);
      const members = current.current.filter((x) => holdOf(x) === hold && x.phase === "holding");
      if (members.length === 0) return;
      const batch = heldBatches.current.get(hold);
      if (batch) {
        heldBatches.current.delete(hold);
        saveBatch(batch);
      }
      // Mark them before an answer can arrive, so the reducer sees them as sending.
      const ids = new Set(members.map((m) => m.key));
      current.current = current.current.map((x) => (ids.has(x.key) ? { ...x, phase: "sending" as const, sendAt: undefined } : x));
      for (const m of members) {
        dispatch({ type: "release", key: m.key });
        void attempt({ ...m, phase: "sending", sendAt: undefined });
      }
    },
    [attempt],
  );

  const start = useCallback(
    (
      botKeys: readonly string[],
      text: string,
      draftKey?: string,
      replyToEntryId?: string,
      opts: ManyOptions & { batch?: string; replyTo?: ReplyTo; suggestionId?: string; backRunId?: string; chatId?: string } = {},
    ): { at: Date; keys: string[] } => {
      const { batch, groupId, draftText, perAgent, attachments, citations, replyTo, suggest, suggestionId, backRunId, chatId } = opts;
      const at = clock();
      if (botKeys.length === 0) return { at, keys: [] };
      const made = botKeys.map((botKey): PendingSend => {
        // Saved batches keep these keys across reloads. Use the first request
        // id as a stable key so a different send can never inherit its controls.
        const clientRequestId = newId();
        const own = perAgent?.[botKey];
        return {
          key: clientRequestId,
          botKey,
          chatId: chatId || undefined,
          text: own?.text ?? text,
          noteIds: own && own.noteIds.length > 0 ? [...own.noteIds] : undefined,
          at,
          // One request id per agent: each send is its own, for retries too.
          clientRequestId,
          phase: holdMs > 0 ? "holding" : "sending",
          sendAt: holdMs > 0 ? new Date(at.getTime() + holdMs) : undefined,
          error: "",
          retryWithNewId: false,
          batch,
          draftKey,
          replyToEntryId,
          groupId,
          draftText,
          attachments: attachments && attachments.length > 0 ? [...attachments] : undefined,
          citations: citations && citations.length > 0 ? [...citations] : undefined,
          replyTo,
          suggest: suggest || undefined,
          suggestionId: suggestionId || undefined,
          backRunId: backRunId || undefined,
        };
      });
      current.current = [...current.current, ...made];
      for (const p of made) dispatch({ type: "start", send: p });
      // The launcher starts on the agent you last wrote to.
      rememberLastAgent(botKeys[0]!);
      const first = made[0]!;
      if (holdMs > 0) timers.current.set(holdOf(first), setTimeout(() => release(first.key), holdMs));
      else for (const p of made) void attempt(p);
      return { at, keys: made.map((p) => p.key) };
    },
    [attempt, clock, holdMs, newId, release],
  );

  const send = useCallback(
    (botKey: string, text: string, replyToEntryId?: string, opts: OneOptions = {}) => {
      void start([botKey], text, opts.draftKey, replyToEntryId, {
        draftText: opts.draftText,
        perAgent: opts.noteIds && opts.noteIds.length > 0 ? { [botKey]: { text, noteIds: opts.noteIds } } : undefined,
        attachments: opts.attachments,
        citations: opts.citations,
        replyTo: opts.replyTo,
        suggest: opts.suggest,
        suggestionId: opts.suggestionId,
        backRunId: opts.backRunId,
        chatId: opts.chatId,
      });
    },
    [start],
  );
  const sendMany = useCallback(
    (botKeys: readonly string[], text: string, draftKey?: string, opts: ManyOptions = {}): SentBatch => {
      const id = `b-${newId()}`;
      const { at, keys } = start(botKeys, text, draftKey, undefined, { ...opts, batch: id });
      const b: SentBatch = { id, text, at: at.getTime(), botKeys: [...botKeys], keys, requests: keys, groupId: opts.groupId };
      if (holdMs > 0) heldBatches.current.set(id, b);
      else saveBatch(b);
      setBatches((list) => [b, ...list.filter((x) => x.id !== b.id)]);
      return b;
    },
    [start, newId, holdMs],
  );

  const undo = useCallback((key: string) => {
    const p = current.current.find((x) => x.key === key);
    if (!p || p.phase !== "holding") return;
    const hold = holdOf(p);
    const t = timers.current.get(hold);
    if (t) clearTimeout(t);
    timers.current.delete(hold);
    const members = new Set(current.current.filter((x) => holdOf(x) === hold && x.phase === "holding").map((x) => x.key));
    current.current = current.current.filter((x) => !members.has(x.key));
    for (const k of members) dispatch({ type: "discard", key: k });
    if (heldBatches.current.delete(hold)) setBatches((list) => list.filter((b) => b.id !== hold));
    // Suggest tasks, Start and Send back were not typed: nothing goes back in the box.
    if (p.suggest || p.suggestionId || p.backRunId) return;
    restoreDraft(p.draftKey ?? p.botKey, p.draftText ?? p.text);
    restoreFiles(p.draftKey ?? p.botKey, p.attachments);
    restoreCitations(p.draftKey ?? p.botKey, p.citations);
    restoreReplyTo(p.draftKey ?? p.botKey, p.replyTo);
  }, []);

  useLeaving(() => {
    for (const p of current.current) if (p.phase === "holding") release(p.key);
  });

  // Taken apart without leaving the page, it sends nothing it still holds.
  useEffect(() => {
    const all = timers.current;
    return () => {
      for (const t of all.values()) clearTimeout(t);
      all.clear();
    };
  }, []);

  const retry = useCallback(
    (key: string) => {
      const p = current.current.find((x) => x.key === key);
      if (!p || p.phase !== "failed") return;
      const next = { ...p, phase: "sending" as const, error: "", at: clock(), clientRequestId: p.retryWithNewId ? newId() : p.clientRequestId };
      dispatch({ type: "retry", key, clientRequestId: next.clientRequestId, at: next.at });
      void attempt(next);
    },
    [attempt, clock, newId],
  );

  const discard = useCallback((key: string) => dispatch({ type: "discard", key }), []);
  const landed = useCallback((keys: readonly string[]) => {
    if (keys.length > 0) dispatch({ type: "landed", keys });
  }, []);
  const applyStatus = useCallback((status: SendStatus) => dispatch({ type: "status", status }), []);

  const value = useMemo(
    () => ({ all, batches, send, sendMany, sendNow: release, undo, retry, discard, landed, applyStatus, holdMs }),
    [all, batches, send, sendMany, release, undo, retry, discard, landed, applyStatus, holdMs],
  );
  return <SendsContext.Provider value={value}>{children}</SendsContext.Provider>;
}

function useSendsContext(): SendsValue {
  const v = useContext(SendsContext);
  if (!v) throw new Error("useSends must be used inside SendsProvider");
  return v;
}

/**
 * Sends to one agent, and the actions on them. `chatId`: the ones in one of
 * its chats, "" for the ones in no chat in particular (DECISIONS 334); Undo
 * puts the words back in that chat's own box.
 */
export function useSends(botKey: string, chatId?: string) {
  const ctx = useSendsContext();
  const pending = useMemo(() => ctx.all.filter((p) => isHere(p, botKey, chatId)), [ctx.all, botKey, chatId]);
  const send = useCallback(
    (text: string, replyToEntryId?: string, opts?: OneOptions) =>
      ctx.send(botKey, text, replyToEntryId, chatId ? { ...opts, chatId, draftKey: opts?.draftKey ?? boxKeyOf(botKey, chatId) } : opts),
    [ctx, botKey, chatId],
  );
  /** Escape in the composer: takes back the newest message if it still waits. True when it did. */
  const undoLatest = useCallback(() => {
    const p = latestHolding(ctx.all, botKey, chatId);
    if (!p) return false;
    ctx.undo(p.key);
    return true;
  }, [ctx, botKey, chatId]);
  return { pending, send, sendNow: ctx.sendNow, undo: ctx.undo, undoLatest, retry: ctx.retry, discard: ctx.discard, landed: ctx.landed };
}

/** Sending to any agents, and every send, for the launcher. */
export function useLauncherSends() {
  const { all, batches, send, sendMany, undo, sendNow, retry, holdMs } = useSendsContext();
  return { all, batches, send, sendMany, undo, sendNow, retry, holdMs };
}

/** Notes on their way in sends this browser still holds or sends, by onTheWayKey: the composers leave them out. */
export function useNotesOnTheWay(): ReadonlySet<string> {
  const { all } = useSendsContext();
  return useMemo(() => {
    const out = new Set<string>();
    for (const p of all) {
      if (p.phase !== "holding" && p.phase !== "sending") continue;
      for (const id of p.noteIds ?? []) out.add(onTheWayKey(id, p.botKey));
    }
    return out;
  }, [all]);
}

/** For lib/live.ts: send events update the sends they belong to. */
export function useApplySendStatus(): (status: SendStatus) => void {
  return useSendsContext().applyStatus;
}
