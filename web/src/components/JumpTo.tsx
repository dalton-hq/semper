import { Fragment, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useNavigate, useRouterState } from "@tanstack/react-router";
import type { Bot, Output } from "../gen/semper/v1/semper_pb";
import { isAway } from "../lib/agents";
import { useAnswers } from "../lib/answers";
import { chatRuns, foundChatItems, holdsWords, type ChatItem } from "../lib/chats";
import { useFoundChats, useOutputs, useSetFavorite, useSnapshot } from "../lib/data";
import { isStarred } from "../lib/favorites";
import { useNow } from "../lib/now";
import { toDate } from "../lib/proto";
import { shortWhen } from "../lib/time";
import { setDraft } from "../lib/drafts";
import { fuzzyMatch } from "../lib/fuzzy";
import { askChoices, parseMention, requestNewDeadline } from "../lib/jump";
import { useLauncherSends } from "../lib/sends";
import { rowNote, type SidebarAgent } from "../lib/sidebar";
import { groupDraftKey } from "../routes/group.$groupId";
import { AgentMark } from "./AgentMark";
import { membersOf } from "../lib/members";
import { outputFacet, OutputMark } from "./AgentOutputs";
import { openAsks } from "./AskCard";
import { Dialog } from "./Dialog";
import { LightShape } from "./Light";

interface Option {
  id: string;
  label: string;
  note: string;
  agent?: SidebarAgent;
  /** Something to do for the agent above it: answer its ask, or a new deadline. */
  sub?: boolean;
  /** Something an agent made or linked (DECISIONS 153): Enter opens it, Shift+Enter goes to its run. */
  output?: Output;
  toRun?: () => void;
  /** One of an agent's chats (DECISIONS 379). */
  chat?: ChatItem;
  go: () => void;
}

export { fuzzyMatch } from "../lib/fuzzy";

/** How many matching agents show what you can do for them. */
const WITH_ACTIONS = 3;
/** How many agents an "@" lists. */
const MENTIONS = 5;
/** How many chats and how many outputs a search lists, and how many letters it needs first. */
const CHATS = 6;
/** How many it asks for: a script's own row stands for its one thread, so some of them are not shown. */
const ASK_CHATS = 20;
const OUTPUTS = 6;
const SEARCH_LETTERS = 2;

/** The agent whose thread is open, from the address. */
function agentOnScreen(path: string): string | undefined {
  const m = /^\/agent\/([^/]+)$/.exec(path);
  return m ? decodeURIComponent(m[1]!) : undefined;
}

/**
 * ⌘K (DESIGN 7.7): jump to an agent, the Inbox or Settings. And three
 * extras: "@agent message" sends it through the normal hold with Undo (a
 * group's message opens its page, where its review is); typing an agent's
 * name, or opening it on that agent's thread, lists what you can do for it:
 * answer its open ask with the actions it has, held with Undo, add it to or
 * remove it from Favorites, or open the add-a-deadline form in its Details.
 * Under them, the chats of every agent whose titles hold the words
 * (DECISIONS 379), then what agents made and linked that the words match
 * (DECISIONS 153): Enter opens one where it lives, Shift+Enter goes to its
 * run. Before two letters are typed there are neither: the sidebar has the
 * recent chats.
 */
export function JumpTo({
  agents,
  onClose,
  onSettings,
  onStopAll,
}: {
  agents: readonly SidebarAgent[];
  onClose: () => void;
  onSettings: () => void;
  /** Stop all's review (DECISIONS 204). */
  onStopAll?: () => void;
}) {
  const navigate = useNavigate();
  const snap = useSnapshot();
  const sends = useLauncherSends();
  const answers = useAnswers();
  const { mutate: setFavorite } = useSetFavorite();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const [query, setQuery] = useState("");
  // By id, not by place: chats and outputs come in while the person moves.
  const [active, setActive] = useState<string>();
  const listId = useId();
  const picked = useRef<HTMLLIElement>(null);
  /** The mouse picked the row: it is in view already, and the list must not move under the pointer. */
  const byMouse = useRef(false);

  const mention = parseMention(query);
  const now = useNow(60_000);
  const search = !mention && query.trim().length >= SEARCH_LETTERS;
  const chats = useFoundChats(query, ASK_CHATS, SEARCH_LETTERS, search);
  const outputs = useOutputs({ botKey: "", query, facet: "", limit: OUTPUTS }, search, SEARCH_LETTERS);
  const looking = chats.looking || outputs.looking;
  // Outputs found for the words before never wait under Enter.
  const made = search && !outputs.behind ? outputs.data?.outputs : undefined;
  const options = useMemo(() => {
    const interrupts = snap.data?.interrupts ?? [];
    const toAgent = (key: string) => void navigate({ to: "/agent/$botKey", params: { botKey: key } });
    const busy = new Set(answers.all.filter((a) => a.phase === "holding" || a.phase === "queued").map((a) => a.interruptId));

    if (mention) {
      // A group chat takes a message like an agent (DECISIONS 124).
      const pickable = agents.filter((a) => !a.bot.gone && !isAway(a.bot) && fuzzyMatch(mention.name, a.bot.name)).slice(0, MENTIONS);
      const groups = (snap.data?.groups ?? []).filter((g) => !g.archived && fuzzyMatch(mention.name, g.name.replace(/\s+/g, "")));
      const text = mention.text;
      return [
        ...pickable.map(
          (a): Option => ({
            id: `send:${a.bot.botKey}`,
            label: `Send to ${a.bot.name}`,
            note: text || "Type the message after the name",
            agent: a,
            go: () => {
              // The thread shows it holding, with Undo, before it goes.
              if (text) sends.send(a.bot.botKey, text);
              toAgent(a.bot.botKey);
            },
          }),
        ),
        ...groups.map(
          (g): Option => ({
            id: `group:${g.id}`,
            label: `Message ${g.name}`,
            note: text ? `${text}. Opens its review` : "Opens its page",
            go: () => {
              if (text) setDraft(groupDraftKey(g.id), text);
              void navigate({ to: "/group/$groupId", params: { groupId: g.id } });
            },
          }),
        ),
      ];
    }

    const actions = (a: SidebarAgent): Option[] => {
      const out: Option[] = [];
      const it = isAway(a.bot) ? undefined : openAsks(interrupts, a.bot.botKey).find((i) => !busy.has(i.id));
      if (it) {
        for (const [i, c] of askChoices(it, a.bot.name).entries()) {
          out.push({
            id: `${a.bot.botKey}:answer:${i}`,
            label: c.label,
            note: it.ask?.prompt || it.title,
            sub: true,
            go: () => {
              answers.answer(it, c.choice);
              if (it.runId) void navigate({ to: "/run/$runId", params: { runId: it.runId } });
              else toAgent(a.bot.botKey);
            },
          });
        }
      }
      if (!a.bot.gone && !a.bot.isGroup) {
        out.push({
          id: `${a.bot.botKey}:deadline`,
          label: `New deadline for ${a.bot.name}`,
          note: "Opens the form in its Details",
          sub: true,
          go: () => {
            requestNewDeadline(a.bot.botKey);
            toAgent(a.bot.botKey);
          },
        });
      }
      if (!a.bot.gone) {
        // A star keeps the agent at the top of the sidebar (DECISIONS 114).
        const starred = isStarred(snap.data, { botKey: a.bot.botKey });
        out.push({
          id: `${a.bot.botKey}:favorite`,
          label: starred ? "Remove from favorites" : "Add to favorites",
          note: starred ? `${a.bot.name} goes back to its place in the sidebar` : `Keeps ${a.bot.name} at the top of the sidebar`,
          sub: true,
          go: () => setFavorite({ botKey: a.bot.botKey, starred: !starred }),
        });
      }
      return out;
    };
    const agentRow = (a: SidebarAgent): Option => ({
      id: a.bot.botKey,
      label: a.bot.name,
      note: rowNote(a),
      agent: a,
      go: () => toAgent(a.bot.botKey),
    });

    const onScreen = query === "" ? agentOnScreen(path) : undefined;
    const matched = agents.filter((a) => fuzzyMatch(query, a.bot.name));
    const ordered = onScreen ? [...matched.filter((a) => a.bot.botKey === onScreen), ...matched.filter((a) => a.bot.botKey !== onScreen)] : matched;
    const rows: Option[] = [];
    ordered.forEach((a, i) => {
      rows.push(agentRow(a));
      const withActions = query !== "" ? i < WITH_ACTIONS : a.bot.botKey === onScreen;
      if (withActions) rows.push(...actions(a));
    });
    const views: Option[] = [
      { id: "new", label: "New chat", note: "ask any agent", go: () => void navigate({ to: "/new" }) },
      { id: "new-bot", label: "New bot", note: "one of your own, in Semper", go: () => void navigate({ to: "/bots/new" }) },
      { id: "connect-bot", label: "Connect your own bot", note: "a script, a command, any agent on this computer", go: () => void navigate({ to: "/bots/connect" }) },
      { id: "inbox", label: "Inbox", note: "what needs you", go: () => void navigate({ to: "/" }) },
      { id: "updates", label: "Updates", note: "what changed in tools and agents", go: () => void navigate({ to: "/updates" }) },
      { id: "settings", label: "Settings", note: "connections and theme", go: onSettings },
      { id: "history", label: "History", note: "every answer, stop and send", go: () => void navigate({ to: "/history" }) },
      ...(onStopAll ? [{ id: "stop-all", label: "Stop all agents", note: "review who works, then stop them", go: onStopAll }] : []),
    ];
    // While the next answer is on its way the last one stays, without what the words no longer match.
    const nameOf = (key: string) => snap.data?.bots.find((b) => b.botKey === key)?.name ?? "";
    const stay = (chats.chats ?? []).filter((c) => !chats.looking || holdsWords(query, c.title, nameOf(c.botKey)));
    const inChats: Option[] = (search && snap.data ? foundChatItems(snap.data, stay).slice(0, CHATS) : []).map((c) => ({
      id: `chat:${c.chat.botKey}#${c.chat.id}`,
      label: c.title,
      note: [chatRuns(c.chat), c.when ? shortWhen(c.when, now) : ""].filter(Boolean).join(", "),
      chat: c,
      go: () => void navigate({ to: "/agent/$botKey/chat/$chatId", params: { botKey: c.chat.botKey, chatId: c.chat.id } }),
    }));
    const found: Option[] = (made ?? []).map((o) => {
      const at = toDate(o.at);
      return {
        id: `output:${o.botKey}:${o.url}`,
        label: o.title,
        note: at ? shortWhen(at, now) : "",
        output: o,
        toRun: () => void navigate({ to: "/run/$runId", params: { runId: o.runId } }),
        // The browser, or the desktop app's link rules: never Semper's own window.
        go: () => void window.open(o.url, "_blank", "noopener,noreferrer"),
      };
    });
    return [...rows, ...views.filter((o) => fuzzyMatch(query, o.label)), ...inChats, ...found];
    // mention is derived from query.
  }, [agents, answers, setFavorite, mention?.name, mention?.text, navigate, onSettings, onStopAll, path, query, sends, snap.data, search, chats.chats, chats.looking, made, now]);

  const current = Math.max(0, options.findIndex((o) => o.id === active));
  const matches = options.filter((o) => !o.sub).length;
  const pickedId = options[current]?.id;
  // In view when the arrows move it, and when rows come in above it.
  useLayoutEffect(() => {
    if (!byMouse.current) picked.current?.scrollIntoView?.({ block: "nearest" });
  }, [current, pickedId, query]);

  const choose = (o: Option | undefined, toRun = false) => {
    if (!o) return;
    onClose();
    if (toRun && o.toRun) o.toRun();
    else o.go();
  };

  const hover = (o: Option) => {
    byMouse.current = true;
    setActive(o.id);
  };

  const moveTo = (i: number) => {
    byMouse.current = false;
    const to = Math.max(0, Math.min(options.length - 1, i));
    setActive(options[to]?.id);
  };

  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    // An input method's own Enter confirms the text, and its Escape drops it: neither is for the dialog.
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) {
      e.stopPropagation();
      return;
    }
    if (e.key === "ArrowDown") {
      e.preventDefault();
      moveTo(current + 1);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      moveTo(current - 1);
    } else if (e.key === "Enter") {
      e.preventDefault();
      choose(options[current], e.shiftKey);
    }
  };

  const failed = [chats.failed ? "chats" : "", search && !looking && outputs.isError ? "outputs" : ""].filter(Boolean).join(" or ");
  let empty = "Nothing matches.";
  if (mention) empty = "No agent or group goes by that name.";
  else if (looking) empty = "Looking.";
  else if (failed) empty = `Semper could not search ${failed}.`;
  let count = "";
  if (search && !looking) {
    if (matches === 0) count = failed ? empty : "No matches";
    else count = matches === 1 ? "1 match" : `${matches} matches`;
  }

  return (
    <Dialog className="jump-box" labelledBy={`${listId}-title`} onClose={onClose}>
      <h2 className="sr-only" id={`${listId}-title`}>
        Jump to
      </h2>
      <input
        data-autofocus
        className="jump-input"
        role="combobox"
        aria-expanded="true"
        aria-controls={listId}
        aria-activedescendant={options[current] ? `${listId}-${current}` : undefined}
        aria-label="Jump to an agent, a chat, a view or an output"
        placeholder="Jump to an agent, a chat, a view or an output, or @agent message"
        value={query}
        onChange={(e) => {
          byMouse.current = false;
          setQuery(e.target.value);
          setActive(undefined);
        }}
        onKeyDown={onKey}
      />
      <ul
        className="jump-list"
        id={listId}
        role="listbox"
        aria-label="Places"
        aria-busy={looking}
        tabIndex={-1}
        onMouseDown={(e) => e.preventDefault()}
      >
        {options.length === 0 ? (
          <li className="jump-empty" role="presentation">{empty}</li>
        ) : (
          options.map((o, i) => {
            if (!o.output && !o.chat) {
              return (
                <li
                  key={o.id}
                  ref={i === current ? picked : undefined}
                  id={`${listId}-${i}`}
                  role="option"
                  aria-selected={i === current}
                  className="jump-option"
                  data-sub={o.sub || undefined}
                  onMouseMove={() => hover(o)}
                  onClick={() => choose(o)}
                >
                  <span className="light-slot">{o.agent && !o.sub ? <LightShape state={o.agent.light} /> : null}</span>
                  <span className="jump-option-label">{o.label}</span>
                  <span className="jump-option-note">{o.note}</span>
                </li>
              );
            }
            const { output, chat } = o;
            const line = chat ? chat.line : output?.context && output.context !== o.label ? output.context : (output?.host ?? "");
            const option = (
              <li
                key={o.id}
                ref={i === current ? picked : undefined}
                id={`${listId}-${i}`}
                role="option"
                aria-selected={i === current}
                className="jump-option jump-output"
                onMouseMove={() => hover(o)}
                onClick={(e) => choose(o, e.shiftKey)}
              >
                {output ? (
                  <OutputMark facet={outputFacet(output)} url={output.url} />
                ) : (
                  <span className="light-slot">{chat ? <LightShape state={chat.light} /> : null}</span>
                )}
                <span className="jump-output-text">
                  <span className="jump-output-head">
                    <span className="jump-option-label">{o.label}</span>
                    {chat ? <span className="sr-only">, {chat.lightWords}, </span> : null}
                    <span className="jump-output-when num">{o.note}</span>
                  </span>
                  <span className="jump-output-from">
                    <OutputAgent botKey={output?.botKey ?? chat?.chat.botKey ?? ""} bots={snap.data?.bots ?? []} />
                    <span className="jump-output-line">{line}</span>
                  </span>
                </span>
              </li>
            );
            const before = options[i - 1];
            return (output ? before?.output : before?.chat) ? (
              option
            ) : (
              <Fragment key={o.id}>
                <li role="presentation" className="jump-group">
                  {output ? "What agents made and linked" : "Chats"}
                </li>
                {option}
              </Fragment>
            );
          })
        )}
      </ul>
      <p className="sr-only" role="status">
        {count}
      </p>
      {options[current]?.output ? <p className="jump-hint">Enter opens it. Shift+Enter goes to the run it came from.</p> : null}
    </Dialog>
  );
}

/** The agent an output came from: its mark and its name; a group chat's mark is its members (DECISIONS 146). */
export function OutputAgent({ botKey, bots }: { botKey: string; bots: readonly Bot[] }) {
  const bot = bots.find((b) => b.botKey === botKey);
  return (
    <span className="jump-output-agent">
      {bot ? <AgentMark bot={bot} members={membersOf(bot, bots)} /> : null}
      {bot?.name ?? botKey.split(":").pop()}
    </span>
  );
}
