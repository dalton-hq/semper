import { useDeferredValue, useId, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useInfiniteQuery } from "@tanstack/react-query";
import { ActionState, HistoryKind, type HistoryEntry } from "../gen/semper/v1/semper_pb";
import { LightShape } from "../components/Light";
import { Topbar } from "../components/Topbar";
import { fromClient } from "../lib/asks";
import { queryKeys, useSemper, useSnapshot } from "../lib/data";
import type { LightState } from "../lib/lights";
import { useNow } from "../lib/now";
import { toDate } from "../lib/proto";
import { dayClock } from "../lib/time";
import { LoadError, Loading } from "./Loading";

// /history (DECISIONS 207): every answer, dismissal, stop and send you made,
// read from Semper's input log. When, which agent, what was shown, what you
// did and where it came from. Read only.

/** The kinds you can filter by, in their words. */
export const HISTORY_KINDS: readonly { kind: HistoryKind; label: string }[] = [
  { kind: HistoryKind.ANSWER, label: "Answers" },
  { kind: HistoryKind.STOP, label: "Stops" },
  { kind: HistoryKind.SEND, label: "Sends" },
  { kind: HistoryKind.DISMISS, label: "Dismissed" },
  { kind: HistoryKind.SNOOZE, label: "Not now" },
  { kind: HistoryKind.ROUTINE, label: "Routines" },
];

const PAGE = 50;

/** How it went, as a light and words; a dismissal or Not now takes effect in Semper at once. */
export function historyState(e: HistoryEntry): { light: LightState; words: string } {
  switch (e.state) {
    case ActionState.DELIVERED:
      return { light: "ran", words: e.kind === HistoryKind.SEND ? "Sent" : "Done" };
    case ActionState.REJECTED:
      return { light: "failed", words: `Refused${e.note ? `: ${e.note.trim().replace(/\.$/, "")}` : ""}` };
    case ActionState.QUEUED:
      return { light: "working", words: "On its way" };
    case ActionState.UNKNOWN:
      return { light: "missed", words: "Semper could not confirm" };
  }
  return { light: "ran", words: "" };
}

function Row({ e, now }: { e: HistoryEntry; now: Date }) {
  const at = toDate(e.at);
  const state = historyState(e);
  const from = fromClient(e.client);
  const body = (
    <>
      <span className="light-slot">
        <LightShape state={state.light} />
      </span>
      <span className="hist-what">
        <span className="hist-agent">{e.agentName || e.botKey}</span>
        <span className="hist-did">{e.what}</span>
      </span>
      {at ? (
        <time className="hist-when num" dateTime={at.toISOString()}>
          {dayClock(at, now)}
        </time>
      ) : null}
      {e.shown ? <span className="hist-shown">{e.shown}</span> : null}
      <span className="hist-meta">{[from ? from.charAt(0).toUpperCase() + from.slice(1) : "", state.words].filter(Boolean).join(". ")}</span>
    </>
  );
  // Its place in the thread: the run, or the agent when there is none.
  return (
    <li>
      {e.runId ? (
        <Link to="/run/$runId" params={{ runId: e.runId }} className="hist-row">
          {body}
        </Link>
      ) : (
        <Link to="/agent/$botKey" params={{ botKey: e.botKey }} className="hist-row">
          {body}
        </Link>
      )}
    </li>
  );
}

export function HistoryRoute() {
  const { data } = useSemper();
  const snap = useSnapshot();
  const now = useNow();
  const searchId = useId();
  const agentId = useId();
  const [typed, setTyped] = useState("");
  const query = useDeferredValue(typed.trim());
  const [botKey, setBotKey] = useState("");
  const [kinds, setKinds] = useState<readonly HistoryKind[]>([]);
  const list = useInfiniteQuery({
    queryKey: queryKeys.history(query, botKey, kinds),
    queryFn: ({ pageParam }) => data.listHistory({ query, botKey, kinds: [...kinds], beforeSeq: pageParam, limit: PAGE }),
    initialPageParam: 0n,
    getNextPageParam: (last) => (last.nextBeforeSeq > 0n ? last.nextBeforeSeq : undefined),
    // What you do elsewhere shows up while it is open.
    refetchInterval: 15_000,
  });
  const entries = list.data?.pages.flatMap((p) => p.entries) ?? [];
  const agents = (snap.data?.bots ?? []).filter((b) => !b.isGroup).sort((a, b) => a.name.localeCompare(b.name));
  const filtered = query !== "" || botKey !== "" || kinds.length > 0;
  const toggle = (k: HistoryKind) => setKinds((ks) => (ks.includes(k) ? ks.filter((x) => x !== k) : [...ks, k]));

  let content;
  if (list.isPending) content = <Loading />;
  else if (list.isError) content = <LoadError error={list.error} />;
  else if (entries.length === 0)
    content = (
      <div className="state-line">
        <p>{filtered ? "Nothing matches." : "Nothing yet."}</p>
        <p>{filtered ? "Try other words, or clear the filters." : "Every answer, stop and send you make shows up here."}</p>
      </div>
    );
  else
    content = (
      <>
        <ol className="hist-list" aria-label="What you did, newest first">
          {entries.map((e) => (
            <Row key={String(e.seq)} e={e} now={now} />
          ))}
        </ol>
        {list.hasNextPage ? (
          <button type="button" className="button button-quiet hist-more" disabled={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
            {list.isFetchingNextPage ? "Loading" : "Load older"}
          </button>
        ) : null}
      </>
    );

  return (
    <>
      <Topbar>
        <div className="topbar-name">
          <h1>History</h1>
        </div>
      </Topbar>
      <div className="view-scroll">
        <div className="column hist-page">
          <p className="upd-lead">Every answer, dismissal, stop and send you made, and where you made it. Semper keeps it from its own log and never changes it.</p>
          <div className="hist-filters">
            <label className="sr-only" htmlFor={searchId}>
              Search the history
            </label>
            <input id={searchId} className="input hist-search" type="search" placeholder="Search" value={typed} onChange={(e) => setTyped(e.target.value)} />
            <label className="sr-only" htmlFor={agentId}>
              Agent
            </label>
            <select id={agentId} className="input hist-agent-pick" value={botKey} onChange={(e) => setBotKey(e.target.value)}>
              <option value="">Every agent</option>
              {agents.map((b) => (
                <option key={b.botKey} value={b.botKey}>
                  {b.name}
                </option>
              ))}
            </select>
          </div>
          <div className="hist-kinds" role="group" aria-label="Kinds">
            {HISTORY_KINDS.map((k) => (
              <button key={k.kind} type="button" className="hist-kind" aria-pressed={kinds.includes(k.kind)} onClick={() => toggle(k.kind)}>
                {k.label}
              </button>
            ))}
          </div>
          {content}
        </div>
      </div>
    </>
  );
}
