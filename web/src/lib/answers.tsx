// Answering asks from Semper (AnswerAsk). Answers live above the routes, like
// sends: one waits out the Undo window from Settings (Off, 3, 5 or 10 s),
// then goes to the daemon once, with its own client_request_id, and follows
// action.* events until a read shows it landed.
//
// What you type into a sign-in or a secret is held apart from
// the answer's record, in memory only, for the Undo window. It goes out with
// the one AnswerAsk and is dropped there: it is never kept to show, to retry
// or to store.
//
// On a paired phone (DECISIONS 223) the answer is signed at the tap, behind
// Face ID or a fingerprint, over exactly what goes out: the ask's version,
// the picks and this request's id. Then it waits out the same Undo window.
// Undo drops the signature with the answer. Cancelling Face ID sends nothing.
import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { AskAction, type ActionStatus, type Interrupt } from "../gen/semper/v1/semper_pb";
import { answersReducer, approveLabel, type DraftEditInit, type LocalAnswer } from "./asks";
import type { StepPicks } from "./picks";
import { queryKeys, useSemper } from "./data";
import { useHold } from "./hold";
import { useLeaving } from "./leaving";
import { thisClient } from "./desktop";
import { signAnswer, signCancelled, type PhoneSigner } from "./deviceAnswer";
import type { DeviceSignature } from "../gen/semper/v1/semper_pb";

export interface Choice {
  action: AskAction;
  /** CHOOSE: the option's value; on a multi-select choice, every pick. */
  values: string[];
  /** The option's label, for the card; empty for Skip. Several picks: their labels. */
  label: string;
  /** CHOOSE on a multi-select choice that takes one: a typed answer beside the picks. */
  text?: string;
  /** CHOOSE on a choice in steps: your picks in each step, in order (DECISIONS 097). */
  steps?: StepPicks[];
  /** SIGN_IN or GIVE_SECRET: what you typed, by field id, and the save box. Sent once, then dropped. */
  typed?: Typed;
  /** SEND_DRAFT on an email you edited: every field as it stands on screen. */
  draft?: DraftEditInit;
}

/** What you typed into a form: write only, never stored or shown again. */
export interface Typed {
  values: Record<string, string>;
  /** Also keep it in the provider's own vault. */
  save: boolean;
}

/** The actions that carry what you typed. */
export function isTyped(action: AskAction): boolean {
  return action === AskAction.SIGN_IN || action === AskAction.GIVE_SECRET;
}

interface AnswersValue {
  all: readonly LocalAnswer[];
  /** Holds the answer for the Undo window, then sends it. */
  answer: (it: Interrupt, choice: Choice) => void;
  undo: (interruptId: string) => void;
  /** Sends a held answer now. */
  answerNow: (interruptId: string) => void;
  /**
   * Approves or denies a run's asks together, each exactly as shown
   * (DECISIONS 206): one Undo window for all, then one AnswerAsks. Undo on
   * any of them takes them all back.
   */
  answerAll: (its: readonly Interrupt[], action: AskAction.APPROVE | AskAction.DENY) => void;
  /** An action.* event. */
  applyAction: (status: ActionStatus) => void;
}

const AnswersContext = createContext<AnswersValue | null>(null);

// The daemon answered and refused: it recorded nothing, so the options can come back.
const REFUSED = new Set([
  Code.InvalidArgument,
  Code.FailedPrecondition,
  Code.NotFound,
  Code.PermissionDenied,
  Code.Unimplemented,
  Code.AlreadyExists,
  Code.OutOfRange,
  Code.Unauthenticated,
]);

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

interface Props {
  children: ReactNode;
  /** Request ids; tests pass a counter. */
  newId?: () => string;
  clock?: () => Date;
  /** The Undo window; Settings decides when unset. */
  holdMs?: number;
  /** On a paired phone: signs each answer (DECISIONS 223). */
  signer?: PhoneSigner;
}

/** What a phone answers on the computer only: what you type, and an email you edited. */
export const COMPUTER_ONLY = "A phone does not send sign-ins, secrets or edited emails. Answer this one on your computer.";

/** What Face ID or the fingerprint prompt says, so the person sees what they sign. */
export function signPrompt(choice: Choice): string {
  switch (choice.action) {
    case AskAction.APPROVE:
      return "Approve";
    case AskAction.DENY:
      return "Deny";
    case AskAction.SKIP:
      return "Skip";
    default:
      return choice.label ? `Answer: ${choice.label}` : "Answer";
  }
}

export function AnswersProvider({ children, newId = () => crypto.randomUUID(), clock = () => new Date(), holdMs: fixedHold, signer }: Props) {
  const { data } = useSemper();
  const queryClient = useQueryClient();
  const storedHold = useHold();
  const holdMs = fixedHold ?? storedHold;
  const [all, dispatch] = useReducer(answersReducer, []);
  const current = useRef(all);
  current.current = all;
  const timers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  // What you typed, by interrupt, until its one AnswerAsk takes it.
  const held = useRef(new Map<string, Typed>());
  // A phone's signature, by interrupt, until its one AnswerAsk takes it.
  const signatures = useRef(new Map<string, DeviceSignature>());

  const attempt = useCallback(
    async (a: LocalAnswer) => {
      const typed = held.current.get(a.interruptId);
      held.current.delete(a.interruptId);
      const deviceSignature = signatures.current.get(a.interruptId);
      signatures.current.delete(a.interruptId);
      if (isTyped(a.action) && !typed) {
        dispatch({ type: "failed", interruptId: a.interruptId, error: "Semper keeps no copy of what you typed. Type it again", definite: true, at: clock() });
        return;
      }
      try {
        const res = await data.answerAsk({
          interruptId: a.interruptId,
          entryHash: a.entryHash,
          action: a.action,
          values: a.values,
          text: a.text ?? "",
          steps: a.steps ?? [],
          clientRequestId: a.clientRequestId,
          formValues: typed ? Object.entries(typed.values).map(([fieldId, value]) => ({ fieldId, value })) : [],
          saveInProvider: typed?.save ?? false,
          draft: a.draft,
          client: thisClient(),
          deviceSignature,
        });
        // The answer to this call is this answer's, whatever id it echoes.
        if (res.status) dispatch({ type: "status", status: { ...res.status, clientRequestId: a.clientRequestId }, at: clock() });
      } catch (e) {
        const refused = e instanceof ConnectError && REFUSED.has(e.code);
        dispatch({ type: "failed", interruptId: a.interruptId, error: reason(e), definite: refused, at: clock() });
      } finally {
        // A fresh read, started after the outcome is recorded: it settles an unknown answer.
        void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }, { cancelRefetch: true });
      }
    },
    [clock, data, queryClient],
  );

  // A run's asks answered together: one call, each answer's status back to its own record.
  const attemptAll = useCallback(
    async (members: readonly LocalAnswer[], together: string) => {
      const first = members[0];
      if (!first) return;
      try {
        const res = await data.answerAsks({
          asks: members.map((a) => ({ interruptId: a.interruptId, entryHash: a.entryHash })),
          action: first.action,
          clientRequestId: together,
          client: thisClient(),
        });
        res.answers.forEach((r, i) => {
          const a = members[i];
          if (a && r.status) dispatch({ type: "status", status: { ...r.status, clientRequestId: a.clientRequestId }, at: clock() });
        });
      } catch (e) {
        const refused = e instanceof ConnectError && REFUSED.has(e.code);
        for (const a of members) dispatch({ type: "failed", interruptId: a.interruptId, error: reason(e), definite: refused, at: clock() });
      } finally {
        void queryClient.invalidateQueries({ queryKey: queryKeys.snapshotAll }, { cancelRefetch: true });
      }
    },
    [clock, data, queryClient],
  );

  const releaseAll = useCallback(
    (together: string) => {
      const t = timers.current.get(together);
      if (t) clearTimeout(t);
      timers.current.delete(together);
      const members = current.current.filter((x) => x.together === together && x.phase === "holding");
      if (members.length === 0) return;
      const at = clock();
      current.current = current.current.map((x) => (members.includes(x) ? { ...x, phase: "queued" as const, sendAt: undefined, at } : x));
      for (const a of members) dispatch({ type: "release", interruptId: a.interruptId, at });
      void attemptAll(members, together);
    },
    [attemptAll, clock],
  );

  const release = useCallback(
    (interruptId: string) => {
      const together = current.current.find((x) => x.interruptId === interruptId && x.phase === "holding")?.together;
      if (together) {
        releaseAll(together);
        return;
      }
      const t = timers.current.get(interruptId);
      if (t) clearTimeout(t);
      timers.current.delete(interruptId);
      const a = current.current.find((x) => x.interruptId === interruptId && x.phase === "holding");
      if (!a) return;
      const at = clock();
      current.current = current.current.map((x) => (x === a ? { ...x, phase: "queued" as const, sendAt: undefined, at } : x));
      dispatch({ type: "release", interruptId, at });
      void attempt(a);
    },
    [attempt, clock, releaseAll],
  );

  const begin = useCallback(
    (it: Interrupt, choice: Choice, clientRequestId: string, signature?: DeviceSignature) => {
      const at = clock();
      const a: LocalAnswer = {
        interruptId: it.id,
        entryId: it.ask?.entryId ?? "",
        botKey: it.botKey,
        action: choice.action,
        values: choice.values,
        label: choice.label,
        text: choice.text,
        steps: choice.steps,
        draft: choice.draft,
        entryHash: it.ask?.entryHash ?? "",
        clientRequestId,
        phase: holdMs > 0 ? "holding" : "queued",
        sendAt: holdMs > 0 ? new Date(at.getTime() + holdMs) : undefined,
        at,
        error: "",
      };
      const old = timers.current.get(it.id);
      if (old) clearTimeout(old);
      if (choice.typed) held.current.set(it.id, { values: { ...choice.typed.values }, save: choice.typed.save });
      else held.current.delete(it.id);
      if (signature) signatures.current.set(it.id, signature);
      else signatures.current.delete(it.id);
      current.current = [...current.current.filter((x) => x.interruptId !== it.id), a];
      dispatch({ type: "start", answer: a });
      if (holdMs > 0) timers.current.set(it.id, setTimeout(() => release(it.id), holdMs));
      else void attempt(a);
    },
    [attempt, clock, holdMs, release],
  );

  const answer = useCallback(
    (it: Interrupt, choice: Choice) => {
      const clientRequestId = newId();
      if (!signer) {
        begin(it, choice, clientRequestId);
        return;
      }
      // An answer the phone cannot send: shown as refused here, so the ask comes back.
      const refuse = (error: string) => {
        const at = clock();
        dispatch({
          type: "start",
          answer: {
            interruptId: it.id,
            entryId: it.ask?.entryId ?? "",
            botKey: it.botKey,
            action: choice.action,
            values: choice.values,
            label: choice.label,
            entryHash: it.ask?.entryHash ?? "",
            clientRequestId,
            phase: "queued",
            at,
            error: "",
          },
        });
        dispatch({ type: "failed", interruptId: it.id, error, definite: true, at });
      };
      if (choice.typed || choice.draft) {
        refuse(COMPUTER_ONLY);
        return;
      }
      const req = {
        interruptId: it.id,
        entryHash: it.ask?.entryHash ?? "",
        action: choice.action,
        values: choice.values,
        text: choice.text ?? "",
        steps: choice.steps ?? [],
        clientRequestId,
      };
      signAnswer(req, signer, signPrompt(choice), clock()).then(
        (signature) => begin(it, choice, clientRequestId, signature),
        // Face ID cancelled: nothing was sent, and the ask stays as it was.
        (e: unknown) => {
          if (!signCancelled(e)) refuse(reason(e) || "This phone could not sign the answer. Nothing was sent.");
        },
      );
    },
    [begin, clock, newId, signer],
  );

  const answerAll = useCallback(
    (its: readonly Interrupt[], action: AskAction.APPROVE | AskAction.DENY) => {
      if (its.length === 0) return;
      const at = clock();
      const together = newId();
      const members: LocalAnswer[] = its.map((it) => ({
        interruptId: it.id,
        entryId: it.ask?.entryId ?? "",
        botKey: it.botKey,
        action,
        values: [],
        label: action === AskAction.APPROVE ? approveLabel(it.ask?.kind ?? "") : "Deny",
        entryHash: it.ask?.entryHash ?? "",
        clientRequestId: newId(),
        phase: holdMs > 0 ? "holding" : "queued",
        sendAt: holdMs > 0 ? new Date(at.getTime() + holdMs) : undefined,
        at,
        error: "",
        together,
      }));
      const ids = new Set(its.map((it) => it.id));
      for (const id of ids) {
        const old = timers.current.get(id);
        if (old) clearTimeout(old);
        timers.current.delete(id);
        held.current.delete(id);
      }
      current.current = [...current.current.filter((x) => !ids.has(x.interruptId)), ...members];
      for (const a of members) dispatch({ type: "start", answer: a });
      if (holdMs > 0) timers.current.set(together, setTimeout(() => releaseAll(together), holdMs));
      else void attemptAll(members, together);
    },
    [attemptAll, clock, holdMs, newId, releaseAll],
  );

  const undo = useCallback((interruptId: string) => {
    // One of a run's asks answered together: Undo takes them all back.
    const together = current.current.find((x) => x.interruptId === interruptId && x.phase === "holding")?.together;
    const ids = together ? current.current.filter((x) => x.together === together && x.phase === "holding").map((x) => x.interruptId) : [interruptId];
    for (const key of [...ids, ...(together ? [together] : [])]) {
      const t = timers.current.get(key);
      if (t) clearTimeout(t);
      timers.current.delete(key);
    }
    for (const id of ids) {
      held.current.delete(id);
      signatures.current.delete(id);
      current.current = current.current.filter((x) => !(x.interruptId === id && x.phase === "holding"));
      dispatch({ type: "undo", interruptId: id });
    }
  }, []);

  const applyAction = useCallback((status: ActionStatus) => dispatch({ type: "status", status, at: clock() }), [clock]);

  useLeaving(() => {
    for (const a of current.current) if (a.phase === "holding") release(a.interruptId);
  });

  // Taken apart without leaving the page, it sends nothing it still holds, and forgets what you typed.
  useEffect(() => {
    const pending = timers.current;
    const typed = held.current;
    const signed = signatures.current;
    return () => {
      for (const t of pending.values()) clearTimeout(t);
      pending.clear();
      typed.clear();
      signed.clear();
    };
  }, []);

  const value = useMemo(() => ({ all, answer, undo, answerNow: release, applyAction, answerAll }), [all, answer, undo, release, applyAction, answerAll]);
  return <AnswersContext.Provider value={value}>{children}</AnswersContext.Provider>;
}

export function useAnswers(): AnswersValue {
  const v = useContext(AnswersContext);
  if (!v) throw new Error("useAnswers must be used inside AnswersProvider");
  return v;
}

/** Your answer to the ask with this entry, if you gave one in this tab. */
export function useLocalAnswer(entryId: string | undefined): LocalAnswer | undefined {
  const { all } = useAnswers();
  return entryId ? all.findLast((a) => a.entryId === entryId) : undefined;
}
