// "Send to…" (DECISIONS 210): hand a message, a run, an output or an Inbox
// item to any other agent, on any provider. The person picks agents from New
// chat's list; one agent's box opens with the words as a citation and a line
// naming where they came from, several open New chat with them. Nothing goes
// until the person adds words and presses Send, and the send keeps its Undo
// window. Also the two quiet lines that record it: "Sent to triage" where the
// words came from, "Handed over from research" on the message that took them.
// And Send back (DECISIONS 308): a finished run's report to the agent whose
// words it worked from, in one click.
import { useCallback, useId, useMemo, useState, type KeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { Link, useNavigate } from "@tanstack/react-router";
import type { HandedOff, Handoff, Message, Run } from "../gen/semper/v1/semper_pb";
import { addCitation, citeWords, type Citation } from "../lib/citations";
import { useSnapshot } from "../lib/data";
import { LAUNCHER_DRAFT, MAX_TARGETS, addTarget, launchTargets, rankTargets, rememberPicks, removeTarget, stepPickable, type LaunchTarget } from "../lib/launcher";
import { withNotes } from "../lib/notes";
import { useCountdownClock, useNow } from "../lib/now";
import { holdLeft } from "../lib/pending";
import { useNotesFor } from "../lib/pinned";
import { backTo, nameOf, sentToWords, signedText, sourceCitation, type SendSource } from "../lib/sendTo";
import { useLauncherSends } from "../lib/sends";
import { AgentMark } from "./AgentMark";
import { AgentOptions, TargetMark } from "./AgentPicker";
import { Dialog } from "./Dialog";
import { COMPOSER_ID } from "./Thread";
import { LAUNCHER_ID } from "./Launcher";

/** The box to focus once the screen it is on has drawn. */
function focusSoon(id: string): void {
  const go = () => document.getElementById(id)?.focus();
  if (typeof requestAnimationFrame === "function") requestAnimationFrame(go);
  else setTimeout(go, 0);
}

interface DialogProps {
  source: SendSource;
  onClose: () => void;
}

/**
 * Pick who gets the words: type to find an agent, Enter or a click adds it,
 * Enter with nothing typed goes on. The agent the words came from is not
 * offered: to quote it, Cite them in its own thread.
 */
export function SendToDialog({ source, onClose }: DialogProps) {
  const snap = useSnapshot();
  const navigate = useNavigate();
  const now = useNow();
  const titleId = useId();
  const listId = useId();
  const [picked, setPicked] = useState<string[]>([]);
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const [problem, setProblem] = useState("");
  const citation = useMemo(() => sourceCitation(source, now), [source, now]);

  const targets = useMemo(() => {
    const all = snap.data ? launchTargets(snap.data) : [];
    return all.map((t) => (t.bot.botKey === source.botKey ? { ...t, pickable: false, why: "Where it came from" } : t));
  }, [snap.data, source.botKey]);
  const chosen = picked.flatMap((k) => targets.filter((t) => t.bot.botKey === k));
  const full = picked.length >= MAX_TARGETS;
  const options = useMemo(() => {
    if (full) return [];
    const taken = new Set(picked);
    return rankTargets(targets, query).map((t) => (taken.has(t.bot.botKey) ? { ...t, pickable: false, why: "Added" } : t));
  }, [targets, query, picked, full]);
  const current = options[active]?.pickable ? active : -1;

  const find = (q: string, keep = picked) => {
    setQuery(q);
    const taken = new Set(keep);
    const next = rankTargets(targets, q).map((t) => (taken.has(t.bot.botKey) ? { ...t, pickable: false } : t));
    setActive(stepPickable(next, -1, 1));
  };

  const add = (t: LaunchTarget | undefined) => {
    if (!t?.pickable) return;
    const next = addTarget(picked, t.bot.botKey);
    setPicked(next);
    setProblem("");
    find("", next);
  };

  const go = () => {
    if (chosen.length === 0) return;
    if (chosen.length === 1) {
      const to = chosen[0]!.bot;
      if (addCitation(to.botKey, citation) === "full") {
        setProblem(`${to.name}'s box holds 5 citations already. Remove one there to add this.`);
        return;
      }
      onClose();
      void navigate({ to: "/agent/$botKey", params: { botKey: to.botKey } }).then(() => focusSoon(COMPOSER_ID));
      return;
    }
    // Several agents: New chat's send to several (DESIGN 7.8), with the words waiting in its box.
    if (addCitation(LAUNCHER_DRAFT, citation) === "full") {
      setProblem("New chat's box holds 5 citations already. Remove one there to add this.");
      return;
    }
    rememberPicks(chosen.map((t) => t.bot.botKey));
    onClose();
    void navigate({ to: "/new" }).then(() => focusSoon(LAUNCHER_ID));
  };

  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setActive((i) => stepPickable(options, options[i]?.pickable ? i : -1, e.key === "ArrowDown" ? 1 : -1));
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (query.trim() === "" && chosen.length > 0) go();
      else add(options[current]);
    } else if (e.key === "Backspace" && query === "" && picked.length > 0) {
      e.preventDefault();
      setPicked(removeTarget(picked, -1));
    }
  };

  const goWords =
    chosen.length === 0 ? "Open" : chosen.length === 1 ? `Open ${chosen[0]!.bot.name}` : `Open New chat with ${chosen.length} agents`;
  const line =
    chosen.length === 0
      ? "Pick an agent. Enter adds the one picked."
      : chosen.length === 1
        ? `Opens ${chosen[0]!.bot.name}'s box with this quoted. Nothing is sent until you press Send there.`
        : `Opens New chat to ${chosen.length} agents with this quoted. Nothing is sent until you press Send there.`;
  const empty = full ? `One message can go to ${MAX_TARGETS} agents at most.` : targets.length === 0 ? "No agents yet." : options.length === 0 ? "No agent matches." : undefined;

  // React passes events up through a portal to where it was opened: an Inbox
  // card reads 1 to 9 as answers, so nothing typed or clicked here goes past.
  const stop = (e: { stopPropagation: () => void }) => e.stopPropagation();
  return createPortal(
    <div onKeyDown={stop} onClick={stop} onMouseDown={stop} onPointerDown={stop}>
    <Dialog labelledBy={titleId} onClose={onClose} className="sendto-dialog">
      <h2 className="dialog-title" id={titleId}>
        Send to…
      </h2>
      <figure className="sendto-source">
        <figcaption className="sendto-from">{citation.from?.line}</figcaption>
        <blockquote className="sendto-words">{citeWords(source.text, 160)}</blockquote>
      </figure>
      <div className="sendto-to" role="group" aria-label="To">
        {chosen.map((t, i) => (
          <span key={t.bot.botKey} className="target">
            <span className="target-chip sendto-chip">
              <TargetMark t={t} />
              <span className="target-chip-name">{t.bot.name}</span>
            </span>
            <button type="button" className="target-remove" aria-label={`Remove ${t.bot.name}`} onClick={() => setPicked(removeTarget(picked, i))}>
              ×
            </button>
          </span>
        ))}
        <input
          className="picker-search sendto-search"
          role="combobox"
          aria-expanded="true"
          aria-controls={listId}
          aria-activedescendant={current >= 0 ? `${listId}-${current}` : undefined}
          aria-label="Find an agent"
          placeholder={chosen.length === 0 ? "Find an agent" : "Add another agent"}
          data-autofocus
          value={query}
          onChange={(e) => find(e.target.value)}
          onKeyDown={onKey}
        />
      </div>
      <AgentOptions id={listId} options={options} current={current} onActive={setActive} onPick={add} empty={empty} />
      <p className="sendto-line" role={problem ? "alert" : undefined}>
        {problem || line}
      </p>
      <div className="sendto-foot">
        <button type="button" className="button button-quiet" onClick={onClose}>
          Cancel
        </button>
        <button type="button" className="button button-primary" disabled={chosen.length === 0} onClick={go}>
          {goWords}
        </button>
      </div>
    </Dialog>
    </div>,
    document.body,
  );
}

/** A quiet "Send to…" that opens the dialog for its source. */
export function SendToButton({ source, className = "text-action sendto-button" }: { source: SendSource; className?: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" className={className} title="Hand this to another agent" onClick={() => setOpen(true)}>
        Send to…
      </button>
      {open ? <SendToDialog source={source} onClose={() => setOpen(false)} /> : null}
    </>
  );
}

/**
 * One click hands words over (DECISIONS 307, 308): the words, who they are
 * from, and the notes that go with the next message to that agent, held for
 * the Undo window.
 */
export function useHandOver(): (botKey: string, source: SendSource, what: { suggestionId?: string; backRunId?: string }) => void {
  const { send } = useLauncherSends();
  const notesFor = useNotesFor();
  const now = useNow();
  return useCallback(
    (botKey, source, what) => {
      const text = signedText(source, now);
      const notes = notesFor(botKey);
      const withThem = notes.length > 0 ? { noteIds: notes.map((n) => n.id) } : {};
      send(botKey, withNotes(notes, text), undefined, { ...what, draftText: text, citations: [sourceCitation(source, now)], ...withThem });
    },
    [send, notesFor, now],
  );
}

interface SendBackProps {
  run: Run;
  /** The run's messages: they say whose words it worked from. */
  messages: readonly Message[] | undefined;
  /** What goes: the run's report. */
  source: SendSource;
  /** Where the report went already. */
  sent: readonly HandedOff[] | undefined;
  /** The runs this agent's own words went to: a report from one of them is an answer, and does not go back again. */
  answers: ReadonlySet<string>;
}

/**
 * Under a finished run that worked from another agent's words (DECISIONS
 * 308): Send back to travel. It shows until the report has gone there, by
 * this button or by Send to….
 */
export function SendBack({ run, messages, source, sent, answers }: SendBackProps) {
  const snap = useSnapshot();
  const data = snap.data;
  if (!data) return null;
  const went = new Set(sent?.map((h) => h.toBotKey));
  const back = backTo(run.botKey, messages, answers).flatMap((key) => {
    const bot = data.bots.find((b) => b.botKey === key);
    return bot && !bot.gone && !went.has(key) ? [bot] : [];
  });
  if (back.length === 0) return null;
  return (
    <div className="run-back">
      {back.map((bot) => (
        <BackTo key={bot.botKey} botKey={bot.botKey} name={bot.name} runId={run.id} source={source} />
      ))}
    </div>
  );
}

function BackTo({ botKey, name, runId, source }: { botKey: string; name: string; runId: string; source: SendSource }) {
  const sends = useLauncherSends();
  const handOver = useHandOver();
  const mine = sends.all.filter((p) => p.backRunId === runId && p.botKey === botKey).at(-1);
  const clock = useCountdownClock(mine?.phase === "holding");
  if (mine?.phase === "holding") {
    return (
      <p className="suggested-hold" role="status">
        Sending back to {name} in {holdLeft(mine, clock)} s.{" "}
        <button type="button" className="text-action" onClick={() => sends.undo(mine.key)}>
          Undo
        </button>
      </p>
    );
  }
  if (mine?.phase === "sending") {
    return (
      <p className="suggested-hold" role="status">
        Sending back to {name}.
      </p>
    );
  }
  // It went: "Sent its report to travel" says so as soon as the run is read again.
  if (mine && mine.phase !== "failed") return null;
  return (
    <>
      <button type="button" className="button" title={`Sends ${source.botName}'s report to ${name}, with Undo`} onClick={() => (mine ? sends.retry(mine.key) : handOver(botKey, source, { backRunId: runId }))}>
        Send back to {name}
      </button>
      {mine ? (
        <p className="suggested-refused" role="alert">
          Not sent back: {mine.error || "The message was not sent."}
        </p>
      ) : null}
    </>
  );
}

/**
 * Where words a run handed over went, quietly, under them (DECISIONS 210):
 * "Sent to triage", each agent a link to its thread at the run they landed in.
 * `lead` names what went when it is not the message above: "Sent its report to".
 */
export function SentToLine({ list, lead = "Sent to" }: { list: readonly HandedOff[] | undefined; lead?: string }) {
  const snap = useSnapshot();
  if (!list || list.length === 0) return null;
  const bots = snap.data?.bots;
  return (
    <p className="msg-sent-to" aria-label={`${lead} ${sentToWords(list.map((h) => nameOf(h.toBotKey, bots))).slice("Sent to ".length)}`}>
      {lead}{" "}
      {list.map((h, i) => {
        const name = nameOf(h.toBotKey, bots);
        return (
          <span key={h.toBotKey}>
            {i === 0 ? "" : i === list.length - 1 ? " and " : ", "}
            {h.toRunId ? (
              <Link to="/run/$runId" params={{ runId: h.toRunId }} className="msg-sent-to-agent">
                {name}
              </Link>
            ) : (
              <Link to="/agent/$botKey" params={{ botKey: h.toBotKey }} className="msg-sent-to-agent">
                {name}
              </Link>
            )}
          </span>
        );
      })}
    </p>
  );
}

/**
 * Over a message you sent that hands another agent's words over: where they
 * came from, each a link to that run (DECISIONS 210). A message that is still
 * waiting says the same from its citations.
 */
export function HandedOverLine({ from }: { from: readonly Pick<Handoff, "botKey" | "runId">[] }) {
  const snap = useSnapshot();
  if (from.length === 0) return null;
  const bots = snap.data?.bots ?? [];
  const seen = new Set<string>();
  const each = from.filter((h) => !seen.has(h.botKey) && seen.add(h.botKey));
  return (
    <p className="msg-handed">
      Handed over from{" "}
      {each.map((h, i) => {
        const bot = bots.find((b) => b.botKey === h.botKey);
        const name = nameOf(h.botKey, bots);
        const body = (
          <>
            {bot ? <AgentMark bot={bot} /> : null}
            <span>{name}</span>
          </>
        );
        return (
          <span key={h.botKey}>
            {i === 0 ? "" : i === each.length - 1 ? " and " : ", "}
            {h.runId ? (
              <Link to="/run/$runId" params={{ runId: h.runId }} className="msg-handed-who">
                {body}
              </Link>
            ) : (
              <Link to="/agent/$botKey" params={{ botKey: h.botKey }} className="msg-handed-who">
                {body}
              </Link>
            )}
          </span>
        );
      })}
    </p>
  );
}

/** Where a waiting message's quotes came from, from its citations. */
export function handedFrom(citations: readonly Citation[] | undefined): { botKey: string; runId: string }[] {
  return (citations ?? []).flatMap((c) => (c.from ? [{ botKey: c.from.botKey, runId: c.from.runId }] : []));
}
