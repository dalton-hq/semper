import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { MessageRole, type ThreadHit } from "../gen/semper/v1/semper_pb";
import { useThreadSearch } from "../lib/data";
import { toDate } from "../lib/proto";
import { dayClock } from "../lib/time";

interface Props {
  botKey: string;
  botName: string;
  now: Date;
  query: string;
  onQuery: (q: string) => void;
  /** Changes each time ⌘F asks for the box again, so it takes the focus back. */
  focusRequest: number;
  onJump: (hit: ThreadHit) => void;
  onClose: () => void;
  /** What the chat a match is in is called, for an agent with chats (DECISIONS 334). */
  chatName?: (chatId: string) => string;
}

/** Who a hit's words are from, the way the thread says it. */
export function hitWho(hit: ThreadHit, botName: string): string {
  if (!hit.entryId) return "Report";
  switch (hit.role) {
    case MessageRole.USER:
      return hit.author.trim() || "You";
    case MessageRole.BOT:
      return hit.author.trim() || botName;
    case MessageRole.APPROVAL:
      return "Ask";
    case MessageRole.SYSTEM:
      return "Note";
    default:
      return "Other entry";
  }
}

/** A hit's place, for its row's key and the active row. */
function hitKey(hit: ThreadHit): string {
  return `${hit.runId}:${hit.entryId}`;
}

/**
 * Search in one agent's thread (DECISIONS 214): ⌘F or the top bar's search.
 * Its messages and reports, newest first, the words found in bold. Arrows
 * move, Enter shows the message in the thread, Escape closes. A read: it
 * records nothing and wakes no agent.
 */
export function ThreadSearch({ botKey, botName, now, query, onQuery, focusRequest, onJump, onClose, chatName }: Props) {
  const input = useRef<HTMLInputElement>(null);
  const listId = useId();
  const res = useThreadSearch(botKey, query);
  const hits = query.trim() ? (res.data?.hits ?? []) : [];
  const [active, setActive] = useState(0);
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, [focusRequest]);
  useEffect(() => setActive(0), [res.data]);

  const jump = (i: number) => {
    const hit = hits[i];
    if (!hit) return;
    setActive(i);
    onJump(hit);
  };
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "Escape") {
      e.preventDefault();
      onClose();
    } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (hits.length === 0) return;
      setActive((a) => (e.key === "ArrowDown" ? Math.min(hits.length - 1, a + 1) : Math.max(0, a - 1)));
    } else if (e.key === "Enter") {
      e.preventDefault();
      jump(active);
    }
  };
  useEffect(() => {
    document.getElementById(`${listId}-${active}`)?.scrollIntoView?.({ block: "nearest" });
  }, [active, listId]);

  const words = query.trim();
  let status = "";
  if (!words) status = `Search ${botName}'s messages and reports.`;
  else if (res.isError) status = "Semper could not search this thread. Try again.";
  else if (res.isPending) status = "Looking.";
  else if (hits.length === 0) status = `Nothing in ${botName}'s thread has these words.`;

  return (
    <aside className="thread-search" aria-label={`Search ${botName}'s thread`}>
      <header className="thread-search-head">
        <input
          ref={input}
          className="thread-search-input"
          type="search"
          value={query}
          placeholder={`Search ${botName}`}
          aria-label={`Search ${botName}'s thread`}
          role="combobox"
          aria-expanded={hits.length > 0}
          aria-controls={listId}
          aria-activedescendant={hits.length > 0 ? `${listId}-${active}` : undefined}
          aria-autocomplete="list"
          spellCheck={false}
          onChange={(e) => onQuery(e.target.value)}
          onKeyDown={onKeyDown}
        />
        <button type="button" className="button button-quiet" aria-label="Close search" onClick={onClose}>
          Close
        </button>
      </header>
      <div className="thread-search-body">
        {status ? (
          <p className="thread-search-status" role={res.isError ? "alert" : "status"}>
            {status}
          </p>
        ) : null}
        <ul className="thread-search-hits" id={listId} role="listbox" aria-label="Matches">
          {hits.map((h, i) => {
            const at = toDate(h.at);
            return (
              <li
                key={hitKey(h)}
                id={`${listId}-${i}`}
                role="option"
                aria-selected={i === active}
                className="thread-search-hit"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => jump(i)}
              >
                <span className="thread-search-hit-head">
                  <span className="thread-search-who">{hitWho(h, botName)}</span>
                  {chatName ? <span className="thread-search-chat">{chatName(h.chatId)}</span> : null}
                  {at ? <span className="num">{dayClock(at, now)}</span> : null}
                </span>
                <span className="thread-search-text">
                  {h.parts.map((p, j) => (p.match ? <mark key={j}>{p.text}</mark> : <span key={j}>{p.text}</span>))}
                </span>
              </li>
            );
          })}
        </ul>
        {res.data?.more && hits.length > 0 ? <p className="thread-search-status">The newest {hits.length} matches. Add a word to find older ones.</p> : null}
      </div>
    </aside>
  );
}
