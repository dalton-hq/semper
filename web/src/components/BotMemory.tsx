// What one of Semper's own bots remembers from one chat to the next
// (DECISIONS 380), in its Details: the note as it is, to read, edit and clear,
// and every change with what was there before. The bot writes most of it, so
// a change says what the bot had used in that chat: words from there can end
// up in the note.
import { useEffect, useId, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import type { Bot, SemperBotMemory, SemperBotMemoryChange } from "../gen/semper/v1/semper_pb";
import { andList, memoryGoesTo } from "../lib/bots";
import { useBotMemory, useSemperBots, useSetBotMemory } from "../lib/data";
import { toDate } from "../lib/proto";
import { dayClock } from "../lib/time";

const linesOf = (text: string) => text.split("\n").filter((l) => l.trim() !== "");

function Lines({ text, label }: { text: string; label: string }) {
  return (
    <ul className="memory-lines" aria-label={label}>
      {linesOf(text).map((l) => (
        <li key={l}>{l}</li>
      ))}
    </ul>
  );
}

/** The note in a box. When the bot changed it meanwhile, your words stay and you see what it says now. */
function MemoryForm({ botId, memory, onDone }: { botId: string; memory: SemperBotMemory; onDone: () => void }) {
  const [text, setText] = useState(memory.text);
  // The version you started from: what comes in later is not yours to write over unseen.
  const [base, setBase] = useState(memory);
  const set = useSetBotMemory(botId);
  const field = useId();
  const size = [...linesOf(text).join("\n")].length;
  const over = size > memory.maxChars;
  const changed = memory.version !== base.version;
  return (
    <form
      className="memory-form"
      aria-label="Edit what it remembers"
      onSubmit={(e) => {
        e.preventDefault();
        if (over || changed || set.isPending) return;
        set.mutate({ text, baseVersion: base.version }, { onSuccess: onDone });
      }}
    >
      <label htmlFor={field} className="sr-only">
        What it remembers, one thing a line
      </label>
      <textarea id={field} className="input" rows={6} value={text} onChange={(e) => setText(e.target.value)} />
      <p className={over ? "field-error" : "field-note"}>
        <span className="num">
          {size.toLocaleString("en-US")} of {memory.maxChars.toLocaleString("en-US")} characters
        </span>
        . One thing a line. What it must always do belongs in its job.
      </p>
      {changed ? (
        <div className="memory-now" role="alert">
          <p>It changed while you were writing. It says now:</p>
          {memory.text ? <Lines text={memory.text} label="What it says now" /> : <p className="about-empty">Nothing.</p>}
          <button type="button" className="button button-quiet" onClick={() => setBase(memory)}>
            Go on with mine
          </button>
        </div>
      ) : set.error ? (
        <p className="field-error" role="alert">
          {ConnectError.from(set.error).rawMessage}
        </p>
      ) : null}
      <div className="deadline-actions">
        <button type="submit" className="button button-primary" disabled={over || changed || set.isPending}>
          Save
        </button>
        <button type="button" className="button button-quiet" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** One change: who, when, the lines, and how it was before. after: what the note said then. */
function Change({ botId, c, after, memory, now }: { botId: string; c: SemperBotMemoryChange; after: string; memory: SemperBotMemory; now: Date }) {
  const set = useSetBotMemory(botId);
  const at = toDate(c.at);
  const same = c.added.length === 0 && c.removed.length === 0;
  // Clear keeps nothing of how it was: no line came or went, and none is left.
  const cleared = same && after === "";
  return (
    <li className="memory-change">
      <p className="memory-who">
        {c.byPerson ? "You" : "The bot"}
        {at ? `, ${dayClock(at, now)}` : ""}
      </p>
      {cleared ? <p>Cleared it.</p> : same ? <p>Changed the order.</p> : null}
      {c.removed.map((l) => (
        <p key={`-${l}`}>
          Took out: <del>{l}</del>
        </p>
      ))}
      {c.added.map((l) => (
        <p key={`+${l}`}>
          Wrote: <ins>{l}</ins>
        </p>
      ))}
      {!c.byPerson && c.hadRead.length > 0 ? <p className="field-note">In a chat that also used {andList(c.hadRead)}. Words from there can end up here.</p> : null}
      {!cleared && c.before !== memory.text ? (
        <button type="button" className="button button-quiet" disabled={set.isPending} onClick={() => set.mutate({ text: c.before, baseVersion: memory.version })}>
          Put it back as it was before this
        </button>
      ) : null}
      {set.error ? (
        <p className="field-error" role="alert">
          {ConnectError.from(set.error).rawMessage}
        </p>
      ) : null}
    </li>
  );
}

function ClearMemory({ botId, memory }: { botId: string; memory: SemperBotMemory }) {
  const [asking, setAsking] = useState(false);
  const set = useSetBotMemory(botId);
  if (!asking) {
    return (
      <button type="button" className="button button-quiet" onClick={() => setAsking(true)}>
        Clear
      </button>
    );
  }
  return (
    <div className="deadline-confirm">
      <p>Clear what it remembers? What it said before goes too, and cannot come back. Its chats stay as they are.</p>
      {set.error ? (
        <p className="field-error" role="alert">
          {ConnectError.from(set.error).rawMessage}
        </p>
      ) : null}
      <div className="deadline-actions">
        <button
          type="button"
          className="button"
          disabled={set.isPending}
          onClick={() => set.mutate({ text: "", baseVersion: memory.version, clear: true }, { onSuccess: () => setAsking(false) })}
        >
          Clear it
        </button>
        <button type="button" className="button button-quiet" onClick={() => setAsking(false)}>
          Keep it
        </button>
      </div>
    </div>
  );
}

export function BotMemory({ bot, now }: { bot: Bot; now: Date }) {
  const memory = useBotMemory(bot.providerBotId);
  const setup = useSemperBots();
  const [editing, setEditing] = useState(false);
  // It writes while it works.
  const { refetch } = memory;
  const at = bot.lastActivityAt?.seconds;
  useEffect(() => void refetch(), [refetch, at]);
  const m = memory.data;
  if (!m) return null;
  const b = setup.data?.bots.find((x) => x.botKey === bot.botKey);
  return (
    <section className="about-section" aria-label="What it remembers">
      <h3>What it remembers</h3>
      {editing ? (
        <MemoryForm botId={bot.providerBotId} memory={m} onDone={() => setEditing(false)} />
      ) : (
        <>
          {m.text ? (
            <Lines text={m.text} label="Its notes" />
          ) : (
            <p className="about-empty">Nothing yet. It writes down what its next chats and runs will need. You can write here too.</p>
          )}
          {b && setup.data ? <p className="field-note">{memoryGoesTo(b.model, setup.data)}</p> : null}
          <div className="deadline-actions">
            <button type="button" className="button button-quiet" onClick={() => setEditing(true)}>
              {m.text ? "Edit" : "Write something"}
            </button>
            {m.text || m.changes.length > 1 ? <ClearMemory botId={bot.providerBotId} memory={m} /> : null}
          </div>
        </>
      )}
      {m.changes.length > 0 ? (
        <details className="memory-changes">
          <summary>{m.changes.length === 1 ? "1 change" : `${m.changes.length} changes`}</summary>
          <ol aria-label="Changes, newest first">
            {m.changes.map((c, i) => (
              <Change key={`${m.version}-${i}`} botId={bot.providerBotId} c={c} after={i === 0 ? m.text : m.changes[i - 1]!.before} memory={m} now={now} />
            ))}
          </ol>
        </details>
      ) : null}
    </section>
  );
}
