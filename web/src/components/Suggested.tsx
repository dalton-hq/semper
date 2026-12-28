// Suggested tasks (DECISIONS 260, DESIGN 7.15): what agents said they could
// take on next, each with Start and Dismiss. Start sends the task back to its
// agent through the normal send path, held for the Undo window; Dismiss waits
// out the same window before it leaves. Nothing starts on its own, and a
// suggestion never needs you: no needs-you hue, no count in the sidebar.
// A task can be for another agent (DECISIONS 307): Send to travel sends it
// there, with who suggested it, and the same Undo.
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { Link } from "@tanstack/react-router";
import { ConnectError } from "@connectrpc/connect";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { SuggestionState, type Bot, type SuggestAsk, type Suggestion } from "../gen/semper/v1/semper_pb";
import { useDismissSuggestion, useSnapshot } from "../lib/data";
import { isAway } from "../lib/agents";
import { launchTargets } from "../lib/launcher";
import { onLeaving } from "../lib/leaving";
import { withNotes } from "../lib/notes";
import { useNotesFor } from "../lib/pinned";
import { useLauncherSends } from "../lib/sends";
import { taskSource } from "../lib/sendTo";
import { agentFor, askLine, countLine, forAnother, openSuggestions, shownSuggestions, sourceWords, startText } from "../lib/suggest";
import { ago, dayClock } from "../lib/time";
import { useNow } from "../lib/now";
import { AgentMark } from "./AgentMark";
import { LightShape } from "./Light";
import { SendToButton, useHandOver } from "./SendTo";

// Dismisses waiting out their Undo window, by suggestion id: when each goes.
// Kept above the screens, so leaving one does not drop or repeat a dismiss,
// and leaving the page sends it (DECISIONS 356).
const holds = new Map<string, { until: number; drop: () => void }>();
const listeners = new Set<() => void>();
let version = 0;
const changed = () => {
  version += 1;
  for (const l of [...listeners]) l();
};

function useDismissHolds(): number {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => version,
  );
}

/** Dismiss with Undo: the hold, then DismissSuggestion. */
function useDismiss(holdMs: number) {
  const dismiss = useDismissSuggestion();
  const mutate = dismiss.mutate;
  useDismissHolds();
  const start = useCallback(
    (id: string) => {
      if (holds.has(id)) return;
      if (holdMs <= 0) {
        mutate(id);
        return;
      }
      const go = () => {
        drop();
        mutate(id);
      };
      const timer = setTimeout(go, holdMs);
      const stay = onLeaving(go);
      const drop = () => {
        clearTimeout(timer);
        stay();
        holds.delete(id);
        changed();
      };
      holds.set(id, { until: Date.now() + holdMs, drop });
      changed();
    },
    [holdMs, mutate],
  );
  const undo = useCallback((id: string) => holds.get(id)?.drop(), []);
  return { start, undo, held: (id: string) => holds.get(id), error: dismiss.error };
}

/** Seconds left of a hold, ticking while it waits. */
function useSecondsLeft(until: number | undefined): number {
  const [, tick] = useState(0);
  useEffect(() => {
    if (until === undefined) return;
    const t = setInterval(() => tick((n) => n + 1), 250);
    return () => clearInterval(t);
  }, [until]);
  return until === undefined ? 0 : Math.max(1, Math.ceil((until - Date.now()) / 1000));
}

function isAwayKey(bots: ReadonlyMap<string, Bot>, key: string): boolean {
  const b = bots.get(key);
  return b !== undefined && isAway(b);
}

interface ItemProps {
  s: Suggestion;
  bot: Bot | undefined;
  /** Every agent that can get a message: who a task for another agent can go to. */
  reachable: readonly Bot[];
  bots: ReadonlyMap<string, Bot>;
  /** Show the agent's look and name: the Inbox, a group's page. */
  showAgent: boolean;
  now: Date;
  dismiss: ReturnType<typeof useDismiss>;
}

function SuggestedItem({ s, bot, reachable, bots, showAgent, now, dismiss }: ItemProps) {
  const sends = useLauncherSends();
  const notesFor = useNotesFor();
  const handOver = useHandOver();
  const name = bot?.name ?? s.botKey;
  const starting = sends.all.find((p) => p.suggestionId === s.id && (p.phase === "holding" || p.phase === "sending" || p.phase === "failed"));
  const dismissing = dismiss.held(s.id);
  const left = useSecondsLeft(starting?.phase === "holding" ? starting.sendAt?.getTime() : dismissing?.until);
  const started = s.state === SuggestionState.STARTED;
  const at = s.at ? timestampDate(s.at) : undefined;

  // A task for another agent: who that is, when Semper can tell, and what goes.
  const handed = forAnother(s, [...bots.values()]);
  const to = handed ? agentFor(s, reachable) : undefined;
  const other = to ?? (handed ? agentFor(s, [...bots.values()]) : undefined);
  const toName = other?.name ?? s.forAgent;
  const source = taskSource({ botKey: s.botKey, name, provider: bot?.provider ?? s.botKey.slice(0, Math.max(0, s.botKey.indexOf(":"))) }, s);
  const doing = handed ? `Sending to ${toName}` : "Starting";

  const send = (target: Bot) => handOver(target.botKey, source, { suggestionId: s.id });
  const start = () => {
    const text = startText(s.title, s.why);
    const notes = notesFor(s.botKey);
    const withThem = notes.length > 0 ? { noteIds: notes.map((n) => n.id) } : {};
    sends.send(s.botKey, withNotes(notes, text), undefined, { suggestionId: s.id, draftText: text, ...withThem });
  };

  let actions;
  if (starting?.phase === "holding") {
    actions = (
      <p className="suggested-hold" role="status">
        {doing} in {left} s.{" "}
        <button type="button" className="text-action" onClick={() => sends.undo(starting.key)}>
          Undo
        </button>
      </p>
    );
  } else if (starting?.phase === "sending") {
    actions = (
      <p className="suggested-hold" role="status">
        {doing}.
      </p>
    );
  } else if (dismissing) {
    actions = (
      <p className="suggested-hold" role="status">
        Dismissing in {left} s.{" "}
        <button type="button" className="text-action" onClick={() => dismiss.undo(s.id)}>
          Undo
        </button>
      </p>
    );
  } else if (!started) {
    actions = (
      <div className="suggested-actions">
        {!handed ? (
          <button type="button" className="button" onClick={start} aria-label={`Start: ${s.title}`}>
            Start
          </button>
        ) : to ? (
          <button type="button" className="button" onClick={() => send(to)} aria-label={`Send to ${to.name}: ${s.title}`}>
            Send to {to.name}
          </button>
        ) : (
          <SendToButton source={source} className="button" />
        )}
        <button type="button" className="button button-quiet" onClick={() => dismiss.start(s.id)} aria-label={`Dismiss: ${s.title}`}>
          Dismiss
        </button>
      </div>
    );
  }

  const refused = starting?.phase === "failed" ? starting.error || "The message was not sent." : s.startError;
  return (
    <li className="suggested-item" data-state={started ? "started" : "open"}>
      <span className="light-slot">
        <LightShape state={started ? "ran" : "quiet"} />
      </span>
      <div className="suggested-body">
        <p className="suggested-title">{s.title}</p>
        {s.why ? <p className="suggested-why">{s.why}</p> : null}
        <p className="suggested-meta">
          {showAgent ? (
            <span className="suggested-agent">
              {bot ? <AgentMark bot={bot} /> : null}
              <span>{name}</span>
            </span>
          ) : null}
          {s.author ? <span>by {s.author}</span> : null}
          {handed ? (
            <span className="suggested-agent">
              <span>for</span>
              {other ? <AgentMark bot={other} /> : null}
              <span>{toName}</span>
            </span>
          ) : null}
          {at ? <span className="num">{ago(at, now)}</span> : null}
          <span>{sourceWords(s)}</span>
        </p>
        {started ? (
          <p className="suggested-started">
            {handed ? "Sent" : "Started"} {s.startedAt ? dayClock(timestampDate(s.startedAt), now) : ""}.{" "}
            {s.startRunId ? (
              <Link to="/run/$runId" params={{ runId: s.startRunId }}>
                Open the run
              </Link>
            ) : (
              `The run shows here once ${handed ? "the agent" : name} has the message.`
            )}
          </p>
        ) : null}
        {refused && !started ? (
          <p className="suggested-refused" role="alert">
            {handed ? "Not sent" : "Not started"}: {refused}
          </p>
        ) : null}
        {handed && !to && !started ? (
          <p className="suggested-why">{other ? `${toName} cannot get messages now.` : `Semper cannot tell which agent ${toName} is.`} Pick who gets it with Send to…, then dismiss this.</p>
        ) : null}
      </div>
      {actions}
    </li>
  );
}

interface Props {
  /** The agents whose suggestions show: one agent, or a group's members. */
  botKeys: readonly string[];
  /** Show each one's agent: the Inbox, a group's page. */
  showAgent?: boolean;
  /** Only the open ones: the Inbox. */
  openOnly?: boolean;
  /** "none": the place has its own heading (the Inbox). */
  heading?: "section" | "none";
}

/**
 * The Suggested section: each suggestion with its title, why, agent, when and
 * how Semper knows it, and Start and Dismiss. It says how many stay, and
 * when the newest Suggest tasks has no list to show: waiting, or answered in
 * the agent's own words. Nothing at all when there is nothing to say.
 */
export function Suggested({ botKeys: asked, showAgent = false, openOnly = false, heading = "section" }: Props) {
  const snap = useSnapshot();
  const now = useNow();
  const { holdMs } = useLauncherSends();
  const dismiss = useDismiss(holdMs);
  const data = snap.data;
  if (!data) return null;
  const bots = new Map(data.bots.map((b) => [b.botKey, b]));
  // Start sends the task to its agent: nothing to start where Semper cannot send (DECISIONS 321).
  const botKeys = asked.filter((k) => !isAwayKey(bots, k));
  const list = openOnly ? openSuggestions(data.suggestions, botKeys) : shownSuggestions(data.suggestions, botKeys);
  const open = list.filter((s) => s.state === SuggestionState.OPEN).length;
  const reachable = list.some((s) => s.forAgent) ? launchTargets(data).flatMap((t) => (t.pickable ? [t.bot] : [])) : [];
  const keys = new Set(botKeys);
  const lines = openOnly
    ? []
    : data.suggestAsks
        .filter((a: SuggestAsk) => keys.has(a.botKey))
        .map((a) => askLine(a, bots.get(a.botKey)?.name ?? a.botKey))
        .filter(Boolean);
  if (list.length === 0 && lines.length === 0) return null;
  return (
    <section className="suggested" aria-label="Suggested">
      {heading === "section" ? <h2 className="section-label">Suggested</h2> : null}
      {lines.map((l) => (
        <p key={l} className="suggested-line" role="status">
          {l}
        </p>
      ))}
      {list.length > 0 ? (
        <ul className="suggested-list">
          {list.map((s) => (
            <SuggestedItem key={s.id} s={s} bot={bots.get(s.botKey)} reachable={reachable} bots={bots} showAgent={showAgent} now={now} dismiss={dismiss} />
          ))}
        </ul>
      ) : null}
      {open > 0 ? <p className="suggested-count">{countLine(open)}</p> : null}
      {dismiss.error ? (
        <p className="suggested-refused" role="alert">
          Not dismissed: {dismiss.error instanceof ConnectError ? dismiss.error.rawMessage : dismiss.error.message}
        </p>
      ) : null}
    </section>
  );
}
