import { useId, useLayoutEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent, type RefObject } from "react";
import { useNavigate } from "@tanstack/react-router";
import { NoteScope, type Note } from "../gen/semper/v1/semper_pb";
import { restoreDraft, useDraft } from "../lib/drafts";
import { withNotes } from "../lib/notes";
import { continueList, startBullet, type ListEdit } from "../lib/lists";
import type { OneOptions } from "../lib/sends";
import { limitsWords, readyAttachments } from "../lib/attachments";
import { useAttachLimits, useConnectorReach, useLimitsAgain, useLinksReplies, useSendStopped, useSnapshot } from "../lib/data";
import { providerName } from "../lib/proto";
import { AttachButton, AttachmentTray, pastedFiles, useComposerFiles, useFileDrop } from "./Attachments";
import { MAX_CITATIONS, citeWords, clearCitations, useCitations, withCitations } from "../lib/citations";
import { MAX_TARGETS, addTarget, dropMention, mentionAt, rankTargets, removeTarget, stepPickable, type LaunchTarget } from "../lib/launcher";
import { useNow } from "../lib/now";
import { forwardCitations } from "../lib/sendTo";
import { commandStates, menuCommands, slashTyping, threadIntent, threadLine, type MenuCommand, type ThreadIntent } from "../lib/threadBox";
import { quoteReply, setReplyTo, useReplyTo, type ReplyTo } from "../lib/replies";
import { CitationTray } from "./Cite";
import { AgentMark } from "./AgentMark";
import { CrossGlyph, SendGlyph } from "./Icons";
import { NotesAdded, useLeftOut } from "./NotesAdded";
import { AgentOptions, TargetMark } from "./AgentPicker";
import { AskAnswer } from "./AskAnswer";
import { ModelAnswer } from "./ModelAnswer";
import { NoteHoldLine } from "./NoteHold";
import { CommandHold, SlashMenu, type BoxCommands } from "./ThreadCommands";
import { COMPOSER_ID, showMessage } from "./Thread";
import { newWorkLine } from "../lib/chats";
import { composerLine, type BoxPlace } from "../lib/official";
import { reachLine } from "../lib/reach";

/**
 * The daemon's safety cap on a message (SendPromptRequest.text): only a
 * runaway paste meets it. Semper sets no length of its own; the provider says
 * when a message is too long for it (DECISIONS 168).
 */
export const MAX_PROMPT = 1_000_000;

interface Props {
  botKey: string;
  botName: string;
  /**
   * With the notes, the files and the quotes the text carries. An ask's own box replies to it (DECISIONS 167).
   * `replyToEntryId`: the message Reply aimed it at, where the provider links a reply (DECISIONS 193).
   */
  onSend: (text: string, opts?: OneOptions, replyToEntryId?: string) => void;
  /** Pinned notes that go above the next message to this agent (DECISIONS 110). */
  notes?: readonly Note[];
  /** Escape: takes back the newest held message. True when there was one. */
  onUndo?: () => boolean;
  /** An agent that reports to Semper (DECISIONS 175): how words reach it, "webhook" or "pickup". */
  route?: string;
  /** "@" and "/" (DECISIONS 211): this agent's commands, and what it can do now. */
  commands?: BoxCommands;
  /** An agent with chats (DECISIONS 334): whose box this is, one chat's or the agent's page's, and the key its draft is kept under. */
  place?: BoxPlace;
  boxKey?: string;
}

/** The send button's name: what Enter does. */
const ACT_LABEL: Record<ThreadIntent["kind"], string> = {
  send: "Send",
  forward: "Send to the agents picked",
  stop: "Stop",
  run: "Run now",
  note: "Pin the note",
  ask: "Ask Semper",
  suggest: "Suggest tasks",
};

/** Grows a textarea with its text, up to its max-height. */
export function useAutosize(ref: RefObject<HTMLTextAreaElement | null>, text: string): void {
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${el.scrollHeight}px`;
  }, [ref, text]);
}

/** The browser's own edit, so Cmd+Z undoes it. False where there is none (jsdom). */
function typeIn(insert: string): boolean {
  try {
    return typeof document.execCommand === "function" && document.execCommand(insert === "" ? "delete" : "insertText", false, insert);
  } catch {
    return false;
  }
}

/**
 * Lists as you write them (DECISIONS 191): a space after "-" or "*" at the
 * start of a line makes it a bullet, "• ". Shift+Enter on a list line starts
 * the next item: the same bullet, or the next number. On an empty item the
 * marker goes and the list ends. Returns the box's key handler, true when it
 * took the key.
 */
export function useListKeys(ref: RefObject<HTMLTextAreaElement | null>, text: string, change: (text: string) => void) {
  const caret = useRef<number | null>(null);
  // Put the caret after the new marker once the text with it is on screen.
  useLayoutEffect(() => {
    if (caret.current === null || !ref.current) return;
    ref.current.setSelectionRange(caret.current, caret.current);
    caret.current = null;
  }, [ref, text]);
  return (e: KeyboardEvent<HTMLTextAreaElement>): boolean => {
    if (e.altKey || e.ctrlKey || e.metaKey || e.nativeEvent.isComposing) return false;
    const el = e.currentTarget;
    let edit: ListEdit | undefined;
    if (e.key === " " && !e.shiftKey) edit = startBullet(el.value, el.selectionStart, el.selectionEnd);
    else if (e.key === "Enter" && e.shiftKey) edit = continueList(el.value, el.selectionStart, el.selectionEnd);
    if (!edit) return false;
    e.preventDefault();
    const value = el.value;
    el.setSelectionRange(edit.from, edit.to);
    if (typeIn(edit.insert)) return true;
    caret.current = edit.from + edit.insert.length;
    change(value.slice(0, edit.from) + edit.insert + value.slice(edit.to));
    return true;
  };
}

/**
 * The composer, pinned under the thread: it grows with the text, Enter sends,
 * Shift+Enter starts a new line (the next item, in a list), and send is off
 * while there is nothing to send.
 * Escape takes back the message that is still waiting to go. The draft is kept
 * per agent while the tab is open (lib/drafts.ts), and so are its files: the
 * clip, a paste or a drop attaches them (DECISIONS 133), and the line under the
 * box says so when this agent's provider cannot take them. Words cited from
 * the thread wait as chips above the text and go as quotes before it
 * (DECISIONS 155). Reply on a message aims it at that message: a chip says
 * which, and the send answers it, linked where the provider can and quoted
 * where it cannot (DECISIONS 193).
 *
 * "@" picks other agents (DECISIONS 211): the message goes to them instead,
 * with this thread's quotes handed over from this agent. "/" lists what the
 * box can do for this agent: /stop, /run a routine, /note to pin one, /ask
 * to ask Semper about it. A command its provider cannot do is shown off with
 * why. The line under the box always says what Enter will do.
 */
export function Composer({ botKey, botName, onSend, onUndo, notes = [], route, commands, place, boxKey = botKey }: Props) {
  const [text, change] = useDraft(boxKey);
  const ref = useRef<HTMLTextAreaElement>(null);
  const [left, toggle, keepAll] = useLeftOut();
  const provider = botKey.slice(0, Math.max(0, botKey.indexOf(":")));
  // Notes go only with a message Semper sends (DECISIONS 110).
  const going = notes.filter((n) => !left.has(n.id));
  const trimmed = text.trim();
  const cites = useCitations(boxKey);
  const reply = useReplyTo(boxKey);
  // A reply to a message you sent goes quoted: no provider is known to link one to your own (DECISIONS 194).
  const linked = useLinksReplies()(provider) && !reply?.mine;
  // The quotes go before your words, the notes above both. A reply the
  // provider cannot link goes as the first quote.
  const words = withCitations(cites, trimmed);
  const body = reply && !linked && words !== "" ? quoteReply(reply, words) : words;
  const tooLong = withNotes(going, body).length > MAX_PROMPT;
  const att = useComposerFiles(boxKey);
  const limitsFor = useAttachLimits();
  const limits = limitsFor(provider);
  const takesNone = (limits?.mimeTypes.length ?? 0) === 0;
  const textOnly = limits?.whyNot || `${providerName(provider)} takes text only, so Semper cannot send it files.`;
  const cannotTake = limitsWords(att.files, limits, providerName(provider));
  useLimitsAgain(cannotTake !== "");
  const ready = readyAttachments(att.files);
  // Semper stopped this provider's sends, or every call (DECISIONS 180, 181): nothing would go.
  const stoppedFor = useSendStopped();
  const stopped = stoppedFor(provider);
  const canSend = (words !== "" || att.files.length > 0) && !tooLong && !cannotTake && !stopped && ready !== undefined;
  useAutosize(ref, text);
  const listKey = useListKeys(ref, text, change);

  // "@" and "/" (DECISIONS 211).
  const now = useNow();
  // Whether the platform can reach Semper now (DECISIONS 301): said where the person writes, only when something stops it.
  const reach = reachLine(
    useConnectorReach().find((r) => r.provider === provider),
    now,
  );
  const ask = commands?.ask.rules;
  const modelAsk = commands?.ask.model;
  const [asked, setAsked] = useState("");
  const [forward, setForward] = useState<string[]>([]);
  const [mention, setMention] = useState<{ start: number; query: string } | null>(null);
  const dismissed = useRef<number | null>(null);
  const [active, setActive] = useState(0);
  const [menuShut, setMenuShut] = useState(false);
  const [menuActive, setMenuActive] = useState(0);
  const [verb, setVerb] = useState<{ key: string; what: string } | null>(null);
  const caret = useRef<number | null>(null);
  const listId = useId();
  const menuId = useId();
  useLayoutEffect(() => {
    if (caret.current === null || !ref.current) return;
    ref.current.setSelectionRange(caret.current, caret.current);
    caret.current = null;
  }, [text]);

  const allTargets = commands?.targets;
  const targets = useMemo(
    () =>
      (allTargets ?? []).map((t) =>
        t.bot.botKey === botKey ? { ...t, pickable: false, why: "This thread" } : forward.includes(t.bot.botKey) ? { ...t, pickable: false, why: "Added" } : t,
      ),
    [allTargets, botKey, forward],
  );
  const chosen = forward.flatMap((k) => targets.filter((t) => t.bot.botKey === k));
  const fullForward = forward.length >= MAX_TARGETS;
  const options = mention && !fullForward ? rankTargets(targets, mention.query) : [];
  const current = options[active]?.pickable ? active : -1;

  const intent: ThreadIntent = commands ? threadIntent(text, forward, commands.facts) : { kind: "send", text: trimmed };
  const states = commands ? commandStates(commands.facts) : undefined;
  const slashQuery = commands && !menuShut ? slashTyping(text) : undefined;
  const menuAll = commands && slashQuery !== undefined ? menuCommands(slashQuery, commands.facts) : [];
  // A command typed whole needs no menu: Enter does it.
  const menuRows = menuAll.length === 1 && menuAll[0]!.insert === text ? [] : menuAll;
  const menuCurrent = menuRows[menuActive]?.enabled ? menuActive : menuRows.findIndex((r) => r.enabled);

  // Forwarded: this thread's quotes and the message it replies to go as words handed over from this agent.
  const handedOver = intent.kind === "forward" ? forwardCitations(cites, reply, { botKey, name: botName, provider }, now) : [];
  const forwardWhy =
    intent.kind !== "forward"
      ? ""
      : handedOver.length > MAX_CITATIONS
        ? `A message hands over ${MAX_CITATIONS} quotes at most, and the message it replies to counts as one. Remove a quote.`
        : (chosen.map((t) => stoppedFor(t.bot.provider)).find(Boolean) ??
          chosen.map((t) => limitsWords(att.files, limitsFor(t.bot.provider), providerName(t.bot.provider))).find(Boolean) ??
          "");
  const forwardBody = withCitations(handedOver, trimmed);
  const acts = ((): boolean => {
    switch (intent.kind) {
      case "send":
        return canSend;
      case "forward":
        return (forwardBody !== "" || att.files.length > 0) && forwardWhy === "" && ready !== undefined && forwardBody.length <= MAX_PROMPT;
      case "stop":
        return states?.stop.enabled === true;
      case "run":
        return intent.routine?.runnable === true;
      case "note":
      case "ask":
        return intent.text !== "";
      case "suggest":
        return states?.suggest.enabled === true;
    }
  })();

  const followMention = (value: string, at: number) => {
    if (!commands) return;
    const m = mentionAt(value, at);
    if (!m) {
      dismissed.current = null;
      if (mention) setMention(null);
      return;
    }
    // Escape closed this "@": it stays closed until you start another.
    if (dismissed.current === m.start) return;
    setMention(m);
    setActive(stepPickable(rankTargets(targets, m.query), -1, 1));
  };

  const pickForward = (t: LaunchTarget | undefined) => {
    if (!t?.pickable || !mention) return;
    setForward(addTarget(forward, t.bot.botKey));
    const next = dropMention(text, mention.start);
    caret.current = next.caret;
    change(next.text);
    setMention(null);
    ref.current?.focus();
  };

  const pickCommand = (row: MenuCommand) => {
    if (!row.enabled) return;
    caret.current = row.insert.length;
    change(row.insert);
    setMenuActive(0);
    ref.current?.focus();
  };

  const clearBox = () => {
    clearCitations(boxKey);
    setReplyTo(boxKey, undefined);
    change("");
    att.clear();
    setForward([]);
    setMention(null);
  };

  const forwardSend = (to: readonly string[]) => {
    commands?.forward(to, { typed: trimmed, text: forwardBody, citations: handedOver, attachments: ready ?? [] });
    clearBox();
  };

  const resetAsk = () => {
    ask?.reset();
    modelAsk?.reset();
    setAsked("");
  };

  /** "Not what you meant?": the question becomes a message to this agent. */
  const askAgent = () => {
    change(asked);
    resetAsk();
    ref.current?.focus();
  };

  const submit = () => {
    if (!acts) return;
    switch (intent.kind) {
      case "send":
        send();
        return;
      case "forward":
        forwardSend(intent.to);
        return;
      case "stop":
        if (commands) setVerb({ key: commands.stop(), what: `Stopping ${botName}` });
        change("");
        return;
      case "run":
        if (commands && intent.routine) setVerb({ key: commands.run(intent.routine), what: `Running ${intent.routine.name}` });
        change("");
        return;
      case "note": {
        const typed = text;
        commands?.pin.start({ text: intent.text, scope: NoteScope.AGENTS, botKeys: [botKey] }, () => restoreDraft(boxKey, typed));
        change("");
        return;
      }
      case "ask":
        // Answered from Semper's own data, over the box. Nothing is sent to any agent.
        setAsked(intent.text);
        if (commands?.ask.modelOn) {
          ask?.reset();
          modelAsk?.ask(intent.text);
        } else {
          modelAsk?.reset();
          ask?.mutate(intent.text);
        }
        change("");
        return;
      case "suggest":
        change("");
        commands?.suggest();
        return;
    }
  };
  const attach = (files: File[]) => (takesNone ? att.setNotice(textOnly) : att.add(files));
  const { dragging, dropProps } = useFileDrop(attach);

  const send = () => {
    if (!canSend) return;
    const files = ready && ready.length > 0 ? { attachments: ready } : undefined;
    // Undo puts back your words and the chips, without the quotes they became.
    const quoted = cites.length > 0 ? { draftText: trimmed, citations: cites } : undefined;
    // Undo aims the composer at the message again; linked, the send answers it.
    const replied = reply ? { draftText: trimmed, replyTo: reply } : undefined;
    const go = (text: string, opts: OneOptions) => (reply && linked ? onSend(text, opts, reply.entryId) : onSend(text, opts));
    // The notes go above the message, exactly as the line above the box shows them.
    if (going.length > 0) go(withNotes(going, body), { noteIds: going.map((n) => n.id), draftText: trimmed, ...quoted, ...replied, ...files });
    else if (files || quoted || replied) go(body, { ...quoted, ...replied, ...files });
    else onSend(trimmed);
    clearCitations(boxKey);
    setReplyTo(boxKey, undefined);
    change("");
    att.clear();
    keepAll();
    ref.current?.focus();
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (mention) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        setActive((i) => stepPickable(options, options[i]?.pickable ? i : -1, e.key === "ArrowDown" ? 1 : -1));
        return;
      }
      if (e.key === "Enter" || e.key === "Tab") {
        e.preventDefault();
        pickForward(options[current]);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        dismissed.current = mention.start;
        setMention(null);
        return;
      }
    }
    if (menuRows.length > 0) {
      if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        const step = e.key === "ArrowDown" ? 1 : -1;
        const n = menuRows.length;
        let i = menuCurrent;
        for (let k = 0; k < n; k++) {
          i = (i + step + n) % n;
          if (menuRows[i]!.enabled) break;
        }
        setMenuActive(i);
        return;
      }
      if ((e.key === "Enter" && !e.shiftKey) || e.key === "Tab") {
        e.preventDefault();
        const row = menuRows[menuCurrent];
        if (row) pickCommand(row);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setMenuShut(true);
        return;
      }
    }
    if (listKey(e)) return;
    // Backspace in an empty box takes the last agent picked with @ off.
    if (e.key === "Backspace" && text === "" && forward.length > 0) {
      e.preventDefault();
      setForward(removeTarget(forward, -1));
      return;
    }
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      submit();
    } else if (e.key === "Escape" && (onUndo?.() || stopReplying())) {
      e.preventDefault();
      e.stopPropagation();
    }
  };

  /** Escape with nothing held to take back: the box stops replying. True when it was. */
  const stopReplying = (): boolean => {
    if (!reply) return false;
    setReplyTo(boxKey, undefined);
    return true;
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    submit();
  };

  const hint = commands ? (
    <p className="composer-hint hint-shortcuts">Enter to send. Shift+Enter for a new line. @ sends it to another agent instead. / lists commands.</p>
  ) : (
    <p className="composer-hint hint-shortcuts">Enter to send. Shift+Enter for a new line. Paste or drop a screenshot to attach it.</p>
  );
  // What Enter does when it does not send to this agent (DECISIONS 211).
  const boxLine = commands && intent.kind !== "send" ? forwardWhy || threadLine(intent, commands.facts, commands.holdMs, chosen.map((t) => ({ name: t.bot.name, provider: providerName(t.bot.provider) }))) : "";
  const answering = (modelAsk !== undefined && modelAsk.state.phase !== "idle") || ask?.data !== undefined || (ask?.error ?? null) !== null || ask?.isPending === true;
  // What Enter does for an agent that reports to Semper: a run through its routine, or a wait.
  const routed = route !== undefined ? composerLine(route, botName, place) : undefined;
  const goesTo = routed ? (reach?.blocked ? reach.text : routed) : place === "page" ? newWorkLine({ provider }) : undefined;
  // The line under the box, when it says more than the keyboard tips: the box names it as its description.
  const hintId = boxLine || stopped || tooLong || att.notice || cannotTake || att.keeping || goesTo ? `${COMPOSER_ID}-hint` : undefined;
  const activeId = mention ? (current >= 0 ? `${listId}-${current}` : undefined) : menuRows.length > 0 && menuCurrent >= 0 ? `${menuId}-${menuCurrent}` : undefined;
  // Suggest tasks (DECISIONS 260): a starter over an empty box while the agent is quiet: not working, nothing docked for you.
  // On an agent's own page, not in one of its chats (DECISIONS 334): tasks are the agent's.
  // Do its job now (DECISIONS 370) stays after a run that failed: that is when it is wanted.
  const starter =
    commands !== undefined &&
    place !== "chat" &&
    states?.suggest.enabled === true &&
    !commands.facts.working &&
    (commands.facts.needsYou !== true || commands.doJob !== undefined) &&
    text === "" &&
    !reply &&
    !answering &&
    chosen.length === 0 &&
    cites.length === 0 &&
    att.files.length === 0;

  return (
    <form className="composer-form" onSubmit={onSubmit} {...dropProps} data-dragging={dragging || undefined}>
      {answering && ask && modelAsk ? (
        <div className="box-answer">
          {modelAsk.state.phase !== "idle" ? (
            <ModelAnswer state={modelAsk.state} onAskAgents={askAgent} />
          ) : ask.error ? (
            <p className="composer-hint" role="alert">
              Semper could not answer: {ask.error instanceof Error ? ask.error.message : "try again"}.
            </p>
          ) : ask.data ? (
            <AskAnswer answer={ask.data} onAskAgents={askAgent} />
          ) : (
            <p className="composer-hint" role="status">
              Semper is reading what it has on {botName}.
            </p>
          )}
          <button type="button" className="text-action box-answer-close" onClick={resetAsk}>
            Close
          </button>
        </div>
      ) : null}
      {mention ? (
        <div className="picker box-picker" data-mode="mention">
          <AgentOptions
            id={listId}
            options={options}
            current={current}
            onActive={setActive}
            onPick={pickForward}
            label="Send it to"
            empty={fullForward ? `One message can go to ${MAX_TARGETS} agents at most.` : options.length === 0 ? "No agent matches." : undefined}
          />
        </div>
      ) : menuRows.length > 0 ? (
        <div className="picker box-picker" data-mode="commands">
          <SlashMenu id={menuId} rows={menuRows} current={menuCurrent} onActive={setMenuActive} onPick={pickCommand} />
        </div>
      ) : null}
      {starter ? (
        <div className="suggest-starter">
          {commands.doJob ? (
            <button type="button" className="suggest-chip" onClick={commands.doJob}>
              Do its job now
            </button>
          ) : null}
          {commands.facts.needsYou !== true ? (
            <>
              <button type="button" className="suggest-chip" onClick={() => commands.suggest()} aria-describedby={`${COMPOSER_ID}-suggest`}>
                Suggest tasks
              </button>
              <span className="suggest-cost" id={`${COMPOSER_ID}-suggest`}>
                {commands.facts.suggestCost}
              </span>
            </>
          ) : null}
        </div>
      ) : null}
      <div className="composer" data-files={att.files.length > 0 || undefined} data-forward={chosen.length > 0 || undefined}>
        {chosen.length > 0 ? (
          <div className="box-forward" role="group" aria-label="Sends to instead">
            <span className="box-forward-to">To</span>
            {chosen.map((t, i) => (
              <span key={t.bot.botKey} className="target">
                <span className="target-chip box-forward-chip">
                  <TargetMark t={t} />
                  <span className="target-chip-name">{t.bot.name}</span>
                </span>
                <button type="button" className="target-remove" aria-label={`Do not send to ${t.bot.name}`} onClick={() => setForward(removeTarget(forward, i))}>
                  ×
                </button>
              </span>
            ))}
          </div>
        ) : null}
        {reply ? <ReplyTray draftKey={boxKey} reply={reply} linked={linked} /> : null}
        {cites.length > 0 ? <CitationTray draftKey={boxKey} citations={cites} /> : null}
        <AttachmentTray files={att.files} onRemove={att.remove} />
        <AttachButton onPick={attach} blocked={takesNone ? () => att.setNotice(textOnly) : undefined} />
        <label htmlFor={COMPOSER_ID} className="sr-only">
          Message {botName}
        </label>
        <textarea
          id={COMPOSER_ID}
          ref={ref}
          rows={1}
          value={text}
          placeholder={`Message ${botName}`}
          aria-describedby={hintId}
          aria-controls={mention ? listId : menuRows.length > 0 ? menuId : undefined}
          aria-activedescendant={activeId}
          aria-autocomplete={commands ? "list" : undefined}
          onChange={(e) => {
            change(e.target.value);
            if (slashTyping(e.target.value) === undefined) setMenuShut(false);
            setMenuActive(0);
            followMention(e.target.value, e.target.selectionStart);
          }}
          onSelect={(e) => {
            const el = e.currentTarget;
            if (el.selectionStart === el.selectionEnd) followMention(el.value, el.selectionStart);
          }}
          onKeyDown={onKeyDown}
          onPaste={(e) => {
            const files = pastedFiles(e);
            if (files.length > 0) attach(files);
          }}
        />
        <button type="submit" className="send" aria-label={ACT_LABEL[intent.kind]} disabled={!acts}>
          <SendGlyph />
        </button>
      </div>
      {/* Under the box, so an ask docked above it meets the box directly. */}
      {/* Only for a message to this agent: a forward, a note or a command takes none of its notes. */}
      {intent.kind !== "send" ? null : <NotesAdded notes={notes} left={left} onToggle={toggle} />}
      {verb && commands ? <CommandHold verbKey={verb.key} what={verb.what} provider={commands.facts.provider} /> : null}
      {commands ? <NoteHoldLine hold={commands.pin} holdMs={commands.holdMs} /> : null}
      {boxLine ? (
        <p className="composer-hint box-line" id={hintId} data-intent={intent.kind} role={forwardWhy ? "alert" : undefined}>
          {boxLine}
        </p>
      ) : stopped ? (
        <p className="composer-hint" id={hintId} role="status">
          {stopped}
        </p>
      ) : tooLong ? (
        <p className="composer-hint" id={hintId} role="alert">
          This is longer than {MAX_PROMPT.toLocaleString("en-US")} characters. Shorten it to send.
        </p>
      ) : att.notice || cannotTake ? (
        <p className="composer-hint composer-hint-files" id={hintId} role="alert">
          {att.notice || cannotTake}
        </p>
      ) : att.keeping ? (
        <p className="composer-hint" id={hintId} role="status">
          Keeping the {att.files.length === 1 ? "file" : "files"} on this computer. Send is on once they are kept.
        </p>
      ) : goesTo ? (
        <p className="composer-hint" id={hintId}>
          {goesTo} <span className="hint-shortcuts">Enter to send. Shift+Enter for a new line.</span>
        </p>
      ) : (
        hint
      )}
    </form>
  );
}

/**
 * The message the box replies to, over the text (DECISIONS 193): who wrote
 * it, its first words, a click to show it, and a cross to stop replying.
 * Where the provider cannot link a reply, it says the message goes quoted.
 */
function ReplyTray({ draftKey, reply, linked }: { draftKey: string; reply: ReplyTo; linked: boolean }) {
  const navigate = useNavigate();
  const snap = useSnapshot();
  const bot = reply.authorBotKey ? snap.data?.bots.find((b) => b.botKey === reply.authorBotKey) : undefined;
  const words = citeWords(reply.text, 60);
  const show = () => {
    if (!showMessage(reply.entryId) && reply.runId) void navigate({ to: "/run/$runId", params: { runId: reply.runId } });
  };
  return (
    <div className="cite-tray reply-tray">
      <div className="cite-chip reply-chip">
        <button
          type="button"
          className="cite-chip-show"
          aria-label={`Show the message you reply to: ${reply.author}, ${words}`}
          title={linked ? citeWords(reply.text, 240) : "It goes quoted above your words."}
          onClick={show}
        >
          <span className="cite-chip-who">
            {bot ? <AgentMark bot={bot} /> : null}
            <span>Replying to {reply.author}</span>
          </span>
          <span className="cite-chip-words">{words}</span>
        </button>
        <button type="button" className="cite-chip-remove" aria-label="Stop replying" onClick={() => setReplyTo(draftKey, undefined)}>
          <CrossGlyph />
        </button>
      </div>
    </div>
  );
}
