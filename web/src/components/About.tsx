import { useEffect, useState, type ReactNode } from "react";
import { ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";
import { DutyWindowState, type Bot, type Duty, type Run } from "../gen/semper/v1/semper_pb";
import { agentLight, agentStateWords, deadlineRecord, reportRecord } from "../lib/agents";
import { SEMPER_PROVIDER } from "../lib/bots";
import { LOCAL_PROVIDER } from "../lib/ownBots";
import { platformFor } from "../lib/connections";
import { useDeleteDuty, useSnapshot } from "../lib/data";
import { groupChatAbout } from "../lib/groupchat";
import { membersOf } from "../lib/members";
import type { LightState } from "../lib/lights";
import { providerName, toDate } from "../lib/proto";
import { allRuns, runEnd, runLight, runWhen } from "../lib/runs";
import { scheduleInWords } from "../lib/schedule";
import { ago, dayClock } from "../lib/time";
import { AgentMark } from "./AgentMark";
import { AgentOutputs } from "./AgentOutputs";
import { AgentTokens } from "./AgentTokens";
import { ConnectionLogo } from "./ConnectionLogo";
import { DeadlineForm } from "./DeadlineForm";
import { Hooks } from "./Hooks";
import { KeepGoingSection } from "./KeepGoing";
import { LightShape } from "./Light";
import { OpenInApp } from "./OpenInApp";
import { Routines } from "./Routines";
import { AgentUpdates } from "./AgentUpdates";
import { BotMemory } from "./BotMemory";
import { ThisBot } from "./SemperBots";

interface Props {
  bot: Bot;
  duties: readonly Duty[];
  /** Its recent runs, newest first. */
  runs: readonly Run[];
  now: Date;
  /** A request from ⌘K to open the add-a-deadline form: a number that changes with each request, 0 for none. */
  addDeadline?: number;
  /** A request from the top bar to turn Keep going on: a number that changes with each request, 0 for none. */
  keepGoing?: number;
  onClose: () => void;
}

const RECENT_RUNS = 5;

/** A deadline window as a light: met or marked done is a streak, missed a ring. Open windows are not decided yet. */
function windowLight(state: DutyWindowState): LightState | undefined {
  switch (state) {
    case DutyWindowState.MET:
    case DutyWindowState.WAIVED:
      return "ran";
    case DutyWindowState.MISSED:
      return "missed";
    default:
      return undefined;
  }
}

function Fact({ term, children }: { term: string; children: ReactNode }) {
  return (
    <li className="fact">
      <span className="fact-term">{term}</span>
      <span className="fact-value">{children}</span>
    </li>
  );
}

function Deadline({ duty, now, onEdit }: { duty: Duty; now: Date; onEdit: () => void }) {
  const { onTime, total } = deadlineRecord([duty]);
  const lights = duty.recentWindows.map((w) => windowLight(w.state)).filter((l): l is LightState => l !== undefined);
  const missed = lights.filter((l) => l === "missed").length;
  const next = toDate(duty.nextDue[0]);
  const [confirming, setConfirming] = useState(false);
  const remove = useDeleteDuty();
  return (
    <div className="deadline" role="group" aria-label={duty.name}>
      <div className="deadline-head">
        <p className="deadline-name">{duty.name}</p>
        <p className="deadline-score num">{total === 0 ? "Not decided yet" : `${onTime} of ${total} on time`}</p>
      </div>
      <p className="deadline-when num">
        {scheduleInWords(duty.schedule)}
        {duty.paused ? ", paused" : ""}
      </p>
      {lights.length > 0 ? (
        <div className="deadline-record" role="img" aria-label={`Last ${lights.length} deadlines: ${onTime} on time, ${missed} missed`}>
          {lights.map((l, i) => (
            <span key={i} className="light-slot">
              <LightShape state={l} />
            </span>
          ))}
        </div>
      ) : null}
      {next && !duty.paused ? <p className="deadline-next num">Next due {dayClock(next, now)}</p> : null}
      {confirming ? (
        <div className="deadline-confirm">
          <p>Delete {duty.name} and its record?</p>
          {remove.error ? (
            <p className="field-error" role="alert">
              {ConnectError.from(remove.error).rawMessage}
            </p>
          ) : null}
          <div className="deadline-actions">
            <button type="button" className="button" disabled={remove.isPending} onClick={() => remove.mutate(duty.id)}>
              Delete it
            </button>
            <button type="button" className="button button-quiet" onClick={() => setConfirming(false)}>
              Keep it
            </button>
          </div>
        </div>
      ) : (
        <div className="deadline-actions">
          <button type="button" className="button button-quiet" onClick={onEdit}>
            Edit
          </button>
          <button type="button" className="button button-quiet" onClick={() => setConfirming(true)}>
            Delete
          </button>
        </div>
      )}
    </div>
  );
}

/**
 * A group chat's members (DECISIONS 146): each with its mark, its name
 * linking to its page, its light and its state in words. Members Semper does
 * not list are counted.
 */
function Members({ bot }: { bot: Bot }) {
  const snap = useSnapshot();
  const roster = snap.data?.bots ?? [];
  const members = membersOf(bot, roster);
  const runs = snap.data ? allRuns(snap.data) : [];
  const unlisted = bot.memberBotKeys.length - members.length;
  return (
    <section className="about-section">
      <h3>Members</h3>
      <ul className="about-members" aria-label="Members">
        {members.map((m) => {
          const last = runs.find((r) => r.botKey === m.botKey);
          const name = (
            <>
              <AgentMark bot={m} />
              <span className="about-member-name">{m.name}</span>
            </>
          );
          return (
            <li key={m.botKey} className="about-member">
              <span className="light-slot">
                <LightShape state={agentLight(m, last)} />
              </span>
              {m.gone ? (
                <span className="about-member-who">{name}</span>
              ) : (
                <Link to="/agent/$botKey" params={{ botKey: m.botKey }} className="about-member-who">
                  {name}
                </Link>
              )}
              <span className="about-member-state">{m.gone ? `removed from ${providerName(m.provider)}` : agentStateWords(m, last)}</span>
            </li>
          );
        })}
      </ul>
      {unlisted > 0 ? <p className="about-empty">{unlisted === 1 ? "And 1 more that Semper does not list." : `And ${unlisted} more that Semper does not list.`}</p> : null}
    </section>
  );
}

/**
 * The agent's details, in a panel beside the thread: who it is and where it
 * runs, what it does, the facts that matter at a glance, its deadlines with
 * their recent record drawn as lights, and its recent runs.
 */
export function About({ bot, duties, runs, now, addDeadline = 0, keepGoing = 0, onClose }: Props) {
  const needs = bot.openInterrupts;
  const last = runs[0];
  const lastAt = last ? runEnd(last) : undefined;
  const platform = platformFor(bot.provider);
  const provider = providerName(bot.provider);
  const recent = runs.slice(0, RECENT_RUNS);
  // Which deadline the form is open for: "new", a duty id, or none.
  const [editing, setEditing] = useState<string | undefined>(undefined);
  const canHaveDeadlines = !bot.isGroup && !bot.gone;
  const snap = useSnapshot();
  const members = membersOf(bot, snap.data?.bots ?? []);
  useEffect(() => {
    if (addDeadline > 0 && canHaveDeadlines) setEditing("new");
  }, [addDeadline, canHaveDeadlines]);

  return (
    <aside className="about" aria-label={`${bot.name} details`}>
      <header className="about-head">
        {platform ? <ConnectionLogo platform={platform} /> : null}
        <div className="about-who">
          <h2>{bot.name}</h2>
          <p>{bot.isGroup ? `${provider} group chat` : bot.provider === SEMPER_PROVIDER ? "Your own bot, in Semper" : bot.provider === LOCAL_PROVIDER ? "Your own bot, on this computer" : `${provider} agent`}</p>
        </div>
        <button type="button" className="button button-quiet" aria-label="Close details" onClick={onClose}>
          Close
        </button>
      </header>

      <div className="about-body">
        <section className="about-section">
          <p className="about-desc">{bot.description || (bot.isGroup ? groupChatAbout(members, bot.memberBotKeys.length) : "It has no description.")}</p>
        </section>

        {bot.isGroup ? <Members bot={bot} /> : null}

        <ul className="facts" aria-label="Facts">
          <Fact term="State">
            <span className="light-slot">
              <LightShape state={agentLight(bot, last)} />
            </span>
            {agentStateWords(bot, last)}
          </Fact>
          <Fact term="Last ran">{lastAt ? ago(lastAt, now) : "Not yet"}</Fact>
          <Fact term="Reports back">{reportRecord(runs, bot.receiptCompliance)}</Fact>
          <Fact term="Needs you">{needs === 0 ? "Nothing" : needs === 1 ? "1 thing" : `${needs} things`}</Fact>
          <AgentTokens bot={bot} />
        </ul>

        {bot.provider === SEMPER_PROVIDER ? <ThisBot bot={bot} now={now} /> : null}
        {bot.provider === SEMPER_PROVIDER ? <BotMemory bot={bot} now={now} /> : null}

        <KeepGoingSection bot={bot} ask={keepGoing} />

        <Routines bot={bot} now={now} />

        {canHaveDeadlines || duties.length > 0 ? (
          <section className="about-section">
            <h3>Deadlines</h3>
            {duties.map((d) =>
              editing === d.id ? (
                <DeadlineForm key={d.id} bot={bot} duty={d} now={now} onDone={() => setEditing(undefined)} />
              ) : (
                <Deadline key={d.id} duty={d} now={now} onEdit={() => setEditing(d.id)} />
              ),
            )}
            {duties.length === 0 && editing !== "new" ? <p className="about-empty">No deadlines yet.</p> : null}
            {editing === "new" ? (
              <DeadlineForm bot={bot} now={now} onDone={() => setEditing(undefined)} />
            ) : canHaveDeadlines && editing === undefined ? (
              <button type="button" className="button deadline-add" onClick={() => setEditing("new")}>
                Add a deadline
              </button>
            ) : null}
          </section>
        ) : null}

        <Hooks bot={bot} now={now} />

        {recent.length > 0 ? (
          <section className="about-section">
            <h3>Recent runs</h3>
            <ul className="about-runs" aria-label="Recent runs">
              {recent.map((r) => {
                const at = toDate(r.openedAt);
                return (
                  <li key={r.id}>
                    <Link to="/run/$runId" params={{ runId: r.id }} className="about-run">
                      <span className="light-slot">
                        <LightShape state={runLight(r)} />
                      </span>
                      <span className="about-run-summary">{r.summary || "No summary"}</span>
                      <span className="about-run-when num">{at ? runWhen(at, now) : ""}</span>
                    </Link>
                  </li>
                );
              })}
            </ul>
          </section>
        ) : null}

        <AgentUpdates bot={bot} now={now} />
        <AgentOutputs bot={bot} now={now} />
      </div>

      <footer className="about-foot">
        <OpenInApp botKey={bot.botKey} botName={bot.name} appBotId={bot.appBotId} />
      </footer>
    </aside>
  );
}
