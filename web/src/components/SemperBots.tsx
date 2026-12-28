// The person's own bots (DECISIONS 339): Settings, Semper bots, with their
// connectors; and "This bot" in a bot's Details.
import { useEffect, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";
import type { Bot, ListSemperBotsResponse, SemperBot } from "../gen/semper/v1/semper_pb";
import { andList, botModelName, todayWords } from "../lib/bots";
import { useArchiveSemperBot, useSemperBots } from "../lib/data";
import { toDate } from "../lib/proto";
import { scheduleInWords, startsAt } from "../lib/schedule";
import { dayClock } from "../lib/time";
import { AddConnector, ConnectorCard } from "./BotConnectors";

function why(err: unknown): string {
  return err ? ConnectError.from(err).rawMessage : "";
}

/** "Every weekday at 09:00. Next 09:00 tomorrow": when a bot runs by itself. */
export function whenItRuns(b: SemperBot, now: Date): string {
  if (!b.schedule) return "When you write to it";
  const words = startsAt(scheduleInWords(b.schedule));
  if (b.schedulePaused) return `${words}, paused`;
  const next = toDate(b.nextRunAt);
  return next ? `${words}. Next ${dayClock(next, now)}` : words;
}

/** What a bot may use, by name: "Tracker, the web and your other agents". */
export function whatItUses(b: SemperBot, setup: ListSemperBotsResponse): string {
  const names = [
    ...setup.connectors.filter((c) => b.connectorIds.includes(c.id)).map((c) => c.name),
    ...(b.web ? ["the web"] : []),
    ...(b.seesBots ? ["what your other agents did"] : []),
  ];
  return names.length > 0 ? andList(names) : "Nothing yet";
}

/** Archive a bot, after a question; or take an archived one back. */
export function ArchiveBot({ b }: { b: SemperBot }) {
  const [asking, setAsking] = useState(false);
  const archive = useArchiveSemperBot();
  const error = archive.error ? (
    <p className="field-error" role="alert">
      {why(archive.error)}
    </p>
  ) : null;
  if (b.archived) {
    return (
      <>
        <button type="button" className="button" disabled={archive.isPending} onClick={() => archive.mutate({ botId: b.id, archived: false })}>
          Take it back
        </button>
        {error}
      </>
    );
  }
  if (!asking) {
    return (
      <button type="button" className="button button-quiet" onClick={() => setAsking(true)}>
        Archive
      </button>
    );
  }
  return (
    <div className="deadline-confirm">
      <p>Archive {b.name}? It stops now, and its schedule with it. Its chats stay, and you can take it back in Settings, Semper bots.</p>
      {error}
      <div className="deadline-actions">
        <button type="button" className="button" disabled={archive.isPending} onClick={() => archive.mutate({ botId: b.id, archived: true }, { onSuccess: () => setAsking(false) })}>
          Archive it
        </button>
        <button type="button" className="button button-quiet" onClick={() => setAsking(false)}>
          Keep it
        </button>
      </div>
    </div>
  );
}

/** Why this count is lower than all the tokens its runs reported (DECISIONS 340). */
const LIMIT_NOTE = "It stops for the day at this limit. What the model reads again from its cache is not counted here, because it costs about a tenth.";

/** In a Semper bot's Details: when it runs, what it thinks with, what it may use, and its settings. */
export function ThisBot({ bot, now }: { bot: Bot; now: Date }) {
  const setup = useSemperBots();
  // What it used today grows as it works.
  const { refetch } = setup;
  const at = bot.lastActivityAt?.seconds;
  useEffect(() => void refetch(), [refetch, at]);
  const b = setup.data?.bots.find((x) => x.botKey === bot.botKey);
  if (!setup.data || !b) return null;
  return (
    <section className="about-section" aria-label="This bot">
      <h3>This bot</h3>
      <ul className="facts" aria-label="How it is set">
        <li className="fact">
          <span className="fact-term">Runs</span>
          <span className="fact-value">{whenItRuns(b, now)}</span>
        </li>
        <li className="fact">
          <span className="fact-term">Thinks with</span>
          <span className="fact-value">{botModelName(b.model, setup.data.models, setup.data.model?.modelName || "The model on this computer")}</span>
        </li>
        <li className="fact">
          <span className="fact-term">May use</span>
          <span className="fact-value">{whatItUses(b, setup.data)}</span>
        </li>
        <li className="fact" title={LIMIT_NOTE}>
          <span className="fact-term">Daily limit</span>
          <span className="fact-value num">
            {todayWords(b)}
            <span className="sr-only">. {LIMIT_NOTE}</span>
          </span>
        </li>
      </ul>
      <div className="deadline-actions">
        <Link to="/agent/$botKey/edit" params={{ botKey: b.botKey }} className="button button-quiet">
          Edit
        </Link>
        <ArchiveBot b={b} />
      </div>
    </section>
  );
}

/** Under an archived bot's thread, where the message box was. */
export function ArchivedBot({ bot }: { bot: Bot }) {
  const setup = useSemperBots();
  const b = setup.data?.bots.find((x) => x.botKey === bot.botKey);
  return (
    <div className="composer-hint">
      <p>You archived {bot.name}, so it cannot get messages.</p>
      {b?.archived ? <ArchiveBot b={b} /> : null}
    </div>
  );
}

function BotCard({ b, setup, now, onLeave }: { b: SemperBot; setup: ListSemperBotsResponse; now: Date; onLeave: () => void }) {
  return (
    <div className="routine" role="group" aria-label={b.name}>
      <div className="routine-head">
        <p className="routine-name">
          <Link to="/agent/$botKey" params={{ botKey: b.botKey }} onClick={onLeave}>
            {b.name}
          </Link>
        </p>
        <p className="routine-state num">{b.archived ? "Archived" : todayWords(b)}</p>
      </div>
      <p className="routine-when">{b.archived ? "It does not run. Its chats are here." : whenItRuns(b, now)}</p>
      <p className="routine-desc">Uses: {whatItUses(b, setup)}</p>
      <div className="deadline-actions">
        {b.archived ? null : (
          <Link to="/agent/$botKey/edit" params={{ botKey: b.botKey }} className="button button-quiet" onClick={onLeave}>
            Edit
          </Link>
        )}
        <ArchiveBot b={b} />
      </div>
    </div>
  );
}

/** Settings, Semper bots: every bot of the person's own, the connectors they use, and what they think with. */
export function SemperBotsSettings({ now, onLeave, onAsk }: { now: Date; onLeave: () => void; onAsk: () => void }) {
  const setup = useSemperBots();
  const [adding, setAdding] = useState(false);
  if (setup.isPending) return <p className="settings-note">Reading your bots.</p>;
  if (setup.isError) {
    const none = setup.error instanceof ConnectError && setup.error.code === Code.Unimplemented;
    return <p className="settings-note">{none ? "This Semper has no bots of its own." : why(setup.error)}</p>;
  }
  const { bots, connectors, model } = setup.data;
  return (
    <>
      <p className="settings-note">
        Bots of your own run in Semper, on this computer, with your own model. They ask you before they change anything, and stop while the computer
        sleeps.
      </p>
      {bots.length === 0 ? <p className="settings-note">No bot yet.</p> : null}
      <ul className="settings-list" aria-label="Your bots">
        {bots.map((b) => (
          <li key={b.id}>
            <BotCard b={b} setup={setup.data} now={now} onLeave={onLeave} />
          </li>
        ))}
      </ul>
      <Link to="/bots/new" className="button" onClick={onLeave}>
        New bot
      </Link>

      <div className="settings-group">
        <h4>Connectors</h4>
        <p className="settings-note">Remote MCP servers your bots may use. Each bot uses only the ones you pick for it.</p>
        <ul className="settings-list" aria-label="Connectors">
          {connectors.map((c) => (
            <li key={c.id}>
              <ConnectorCard c={c} bots={bots} />
            </li>
          ))}
        </ul>
        {adding ? (
          <AddConnector onDone={() => setAdding(false)} />
        ) : (
          <button type="button" className="button" onClick={() => setAdding(true)}>
            Add a connector
          </button>
        )}
      </div>

      <div className="settings-group">
        <h4>What they think with</h4>
        <p className="settings-note">
          {model?.whyNot ||
            (model?.where === "anthropic"
              ? "Claude, with your Anthropic API key. Each bot picks its model."
              : model?.where === "local"
                ? `${model.modelName}, on this computer.`
                : model?.where === "codex"
                  ? `${model.modelName}, on the account the Codex on this computer is signed in with.`
                : "No model yet, so no bot can run.")}
        </p>
        <button type="button" className="button bot-model-set" onClick={onAsk}>
          {model?.where ? "Change it in Ask Semper" : "Set one up in Ask Semper"}
        </button>
      </div>
    </>
  );
}
