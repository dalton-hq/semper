// Live updates: GetSnapshot first, then WatchEvents from its seq (ARCHITECTURE 12).
// Each event refreshes the queries it touches; a reset refreshes everything.
// One tab in the browser holds the stream and shares its events with the rest
// (lib/liveShare.ts, DECISIONS 165); it reconnects with backoff from the last
// seq it saw. A page kept for Back holds nothing until it shows again.
import { useEffect, useRef } from "react";
import { useQueryClient, type QueryKey } from "@tanstack/react-query";
import { Verb, type ActionStatus, type GetRunResponse, type SendStatus, type WatchEventsResponse } from "../gen/semper/v1/semper_pb";
import { queryKeys, snapshotQuery, useSemper, useSnapshot } from "./data";
import { noteAlive } from "./alive";
import { browserEnv, followEvents } from "./liveShare";
import { isConnectorProvider } from "./connector";

/** The query keys an event makes stale. "all" for a reset. */
export function staleKeys(ev: WatchEventsResponse): QueryKey[] | "all" {
  if (ev.reset) return "all";
  if (ev.heartbeat) return [];
  const e = ev.entity;
  switch (e.case) {
    case "run":
      // A run's artifacts ride on it: its agent's outputs, and everyone's, may have changed.
      return [
        queryKeys.runs(e.value.botKey),
        queryKeys.run(e.value.id),
        queryKeys.snapshotAll,
        queryKeys.outputsOf(e.value.botKey),
        queryKeys.outputsOf(""),
        // Its report and its counts: the agent's thread search and token totals (DECISIONS 214, 217).
        queryKeys.threadSearchOf(e.value.botKey),
        queryKeys.agentTokens(e.value.botKey),
        // Its chat's newest run is this one, or no longer is (DECISIONS 334).
        queryKeys.chats(e.value.botKey),
      ];
    case "chat":
      return [queryKeys.snapshotAll, queryKeys.chats(e.value.botKey)];
    case "message":
      // A message names its run, not its agent; the run event that follows refreshes the list.
      return [queryKeys.run(e.value.runId)];
    case "bot":
      // An agent that reports to Semper checked in: official mode's guide lists it too (DECISIONS 175).
      if (e.value.provider === "grokbot-official") return [queryKeys.snapshotAll, queryKeys.officialAll];
      // A connector platform's agent reported (DECISIONS 198): its setup sheet lists it.
      return isConnectorProvider(e.value.provider) ? [queryKeys.snapshotAll, queryKeys.connectorAll] : [queryKeys.snapshotAll];
    case "interrupt":
    case "duty":
      return [queryKeys.snapshotAll];
    case "provider":
      return [queryKeys.snapshotAll, queryKeys.providers];
    case "favorite":
      // A star moved: the snapshot's favorites show it (DECISIONS 114).
      return [queryKeys.snapshotAll];
    case "suggestion":
    case "suggestAsk":
      // A suggested task came, started or left, or an ask was answered (DECISIONS 260): the snapshot holds them.
      return [queryKeys.snapshotAll];
    case "hook":
      // A hook was saved, turned on, paused or removed (DECISIONS 218); a mailbox counts its hooks.
      return [queryKeys.hooksAll, queryKeys.mailboxes];
    case "hookEvent":
      // A hook matched, sent, held or dropped something: its log, and its counts on the hook.
      return [queryKeys.hookEvents(e.value.hookId), queryKeys.hooksAll];
    case "update":
      // A tool or an agent's setup changed: the lists, the unseen count and a tool's version (DECISIONS 149).
      return [queryKeys.updatesAll, queryKeys.snapshotAll, queryKeys.providers];
    case "send": {
      // A send in a batch moved on: the batch's record shows it (and, once known, its run).
      const batch = e.value.batchId ? [queryKeys.batchesAll] : [];
      return e.value.runId ? [queryKeys.runs(e.value.botKey), queryKeys.run(e.value.runId), ...batch] : batch;
    }
    case "action":
      switch (e.value.verb) {
        case Verb.RATE:
          return [queryKeys.runs(e.value.botKey)];
        case Verb.STOP:
        case Verb.ROUTINE: // routines ride on the roster: the bot in the snapshot shows the change
          return [queryKeys.snapshotAll];
        default:
          // An answer to an ask moved on: the ask's interrupt shows it.
          return [queryKeys.snapshotAll];
      }
    default:
      return [queryKeys.snapshotAll];
  }
}

/**
 * A message landed in a run: the runs already read whose words it carried
 * link to it from now on ("Sent to planner"), and know an answer from it when
 * it comes back (DECISIONS 308). The event does not say which they are.
 */
export function handedRuns(cached: readonly (readonly [QueryKey, GetRunResponse | undefined])[], sent: SendStatus): QueryKey[] {
  if (!sent.runId) return [];
  return cached.filter(([, r]) => r?.handedOff.some((h) => h.toBotKey === sent.botKey && h.toRunId !== sent.runId)).map(([key]) => key);
}

/** Follows WatchEvents while mounted. Send and action events go to their handlers. */
interface Handlers {
  /** send.* events: a message you sent moved on. */
  onSend: (status: SendStatus) => void;
  /** action.* events: an answer you gave moved on. */
  onAction: (status: ActionStatus) => void;
}

export function useLiveUpdates(handlers: Handlers): void {
  const { data, since, demo } = useSemper();
  const queryClient = useQueryClient();
  const snap = useSnapshot();
  const ready = snap.data !== undefined;
  const handlersRef = useRef(handlers);
  handlersRef.current = handlers;

  useEffect(() => {
    if (!ready) return;
    const after = queryClient.getQueryData<{ seq: bigint }>(queryKeys.snapshot(since))?.seq ?? 0n;

    // Refreshes are batched: one event burst, one refetch per query.
    let stale: QueryKey[] = [];
    let flushTimer: ReturnType<typeof setTimeout> | undefined;
    const flush = () => {
      flushTimer = undefined;
      const keys = stale;
      stale = [];
      const seen = new Set<string>();
      for (const key of keys) {
        const id = JSON.stringify(key);
        if (seen.has(id)) continue;
        seen.add(id);
        void queryClient.invalidateQueries({ queryKey: key });
      }
    };

    const follow = followEvents({
      after,
      // The demo source lives in the page, a made-up night per tab: nothing to share.
      env: demo ? { visible: () => document.visibilityState === "visible" } : browserEnv(),
      watch: (afterSeq, signal) => data.watchEvents({ afterSeq }, { signal }),
      apply: (ev) => {
        if (ev.entity.case === "send") handlersRef.current.onSend(ev.entity.value);
        if (ev.entity.case === "action") handlersRef.current.onAction(ev.entity.value);
        const keys = staleKeys(ev);
        if (keys === "all") return;
        if (ev.entity.case === "send") keys.push(...handedRuns(queryClient.getQueriesData<GetRunResponse>({ queryKey: ["run"] }), ev.entity.value));
        if (keys.length === 0) return;
        stale.push(...keys);
        flushTimer ??= setTimeout(flush, 60);
      },
      onAlive: (alive) => {
        noteAlive(queryClient, alive);
        // Back: what failed to load meanwhile loads again.
        if (alive === "up") void queryClient.invalidateQueries();
      },
      // A reset, or events this tab missed: refetch everything and follow from the snapshot's seq.
      refresh: async () => {
        await queryClient.invalidateQueries();
        const fresh = await queryClient.fetchQuery(snapshotQuery(data, since));
        return fresh.seq;
      },
    });

    // A page kept for Back holds no connection: Chrome allows 6 to a host (DECISIONS 165).
    const onHide = () => follow.pause();
    const onShow = (e: PageTransitionEvent) => {
      if (e.persisted) follow.resume();
    };
    // Shown again (or thawed): catch up on what a hidden tab missed.
    const onVisible = () => {
      if (document.visibilityState === "visible") follow.poke();
    };
    window.addEventListener("pagehide", onHide);
    window.addEventListener("pageshow", onShow);
    document.addEventListener("visibilitychange", onVisible);
    document.addEventListener("resume", onVisible);

    return () => {
      window.removeEventListener("pagehide", onHide);
      window.removeEventListener("pageshow", onShow);
      document.removeEventListener("visibilitychange", onVisible);
      document.removeEventListener("resume", onVisible);
      follow.stop();
      if (flushTimer) clearTimeout(flushTimer);
    };
  }, [ready, data, since, demo, queryClient]);
}

const VIEWING_EVERY_MS = 20_000;

/**
 * Tells the daemon which agent is on screen, so it reads that agent often
 * (SetViewing, TTL 30 s). The first call says the person opened it, which
 * wakes sleeping agents; the heartbeat after does not.
 */
export function useViewing(botKey: string | undefined): void {
  const { data } = useSemper();
  useEffect(() => {
    if (!botKey) return;
    const ctrl = new AbortController();
    const tell = (opened: boolean) => {
      data.setViewing({ botKeys: [botKey], opened }, { signal: ctrl.signal }).catch(() => {
        // Only a hint for the poller: the next call tries again.
      });
    };
    tell(true);
    const t = setInterval(() => tell(false), VIEWING_EVERY_MS);
    return () => {
      clearInterval(t);
      ctrl.abort();
    };
  }, [data, botKey]);
}
