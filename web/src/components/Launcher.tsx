import { Fragment, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { MODE_WORDS, SLASH_WORDS, boxMode, defaultMode, hasSlashWord, modeLine, type BoxMode } from "../lib/ask";
import { useAskModel, useAskSemper, useAttachLimits, useLimitsAgain, useModelAsk, useSnapshot, useSuggestTargets } from "../lib/data";
import { restoreDraft, useDraft } from "../lib/drafts";
import { canGet } from "../lib/groups";
import {
  LAUNCHER_DRAFT,
  MAX_TARGETS,
  addTarget,
  defaultTarget,
  dropMention,
  launchTargets,
  mentionAt,
  rankTargets,
  readLastAgent,
  recentTargets,
  removeTarget,
  replaceTarget,
  stepPickable,
  takePicks,
  type LaunchTarget,
} from "../lib/launcher";
import { NoteScope, type Note } from "../gen/semper/v1/semper_pb";
import { withNotes } from "../lib/notes";
import { pickupsOf } from "../lib/official";
import { clearCitations, useCitations, withCitations } from "../lib/citations";
import { CitationTray } from "./Cite";
import { useNotesFor } from "../lib/pinned";
import { providerName } from "../lib/proto";
import { useLauncherSends } from "../lib/sends";
import { countSend } from "../lib/suggestCounts";
import { dayClock } from "../lib/time";
import { groupDraftKey } from "../routes/group.$groupId";
import { AskAnswer } from "./AskAnswer";
import { AskModelSetup } from "./AskModelSetup";
import { askModelLine } from "../lib/askModel";
import { ModelAnswer } from "./ModelAnswer";
import { EVERYONE_CAP, EveryoneReview } from "./EveryoneReview";
import { NoteHoldLine, useHeldPin } from "./NoteHold";
import { NotesAdded, useLeftOut } from "./NotesAdded";
import { Suggestions } from "./Suggestions";
import { ChoiceNotice } from "./ChoiceNotice";
import { MAX_PROMPT, useAutosize, useListKeys } from "./Composer";
import { AttachButton, AttachmentTray, pastedFiles, useComposerFiles, useFileDrop } from "./Attachments";
import { limitsWords, readyAttachments, type ComposerFile } from "../lib/attachments";
import type { AttachmentLimits } from "../gen/semper/v1/semper_pb";
import { AgentMark } from "./AgentMark";
import { AgentOptions, TargetMark } from "./AgentPicker";
import { ModeGlyph, SendGlyph } from "./Icons";

/** The launcher's textarea, so the New chat shortcut can focus it. */
export const LAUNCHER_ID = "launcher-input";

// The launcher keeps its own draft, apart from each agent's.
const DRAFT_KEY = LAUNCHER_DRAFT;

/**
 * Why the files cannot go with this message, in one sentence, or "": files go
 * with a message to agents, each of whose providers takes them (DECISIONS 133).
 */
function filesWhy(
  mode: string,
  chosen: readonly { bot: { provider: string } }[],
  files: readonly ComposerFile[],
  limitsOf: (provider: string) => AttachmentLimits | undefined,
): string {
  if (files.length === 0) return "";
  if (mode === "everyone") return "Files go with a message to agents you pick. Send to everyone takes text only for now.";
  if (mode !== "send") return "Files go only with a message to agents. Ask Semper and notes take text only.";
  for (const p of new Set(chosen.map((t) => t.bot.provider))) {
    const why = limitsWords(files, limitsOf(p), providerName(p));
    if (why) return why;
  }
  return "";
}

const LIMIT_WORDS = `One message can go to ${MAX_TARGETS} agents at most.`;

/** What the picker says in place of its list, if anything. */
export function pickerEmpty(full: boolean, targets: number, options: number): string | undefined {
  if (full) return `${LIMIT_WORDS} Take one off to add another.`;
  if (targets === 0) return "No agents yet. Semper cannot create agents, so pick one once a platform you connected has some.";
  if (options === 0) return "No agent matches.";
  return undefined;
}

interface Picker {
  /**
   * "add": from Add or "@" typed in the message, adds an agent.
   * "replace": from an agent's chip, puts another agent in its place.
   */
  mode: "add" | "replace";
  /** "@" typed in the message drives the query; otherwise the picker has a search box. */
  mention: boolean;
  query: string;
  /** Mention: where the "@" is in the text. */
  start: number;
  /** Replace: which chip. */
  index: number;
}

/** "blog", "blog and triage", "blog, triage and muninn", each with its mark or its provider's logo. */
function AgentList({ list }: { list: readonly LaunchTarget[] }) {
  return (
    <>
      {list.map((t, i) => (
        <Fragment key={t.bot.botKey}>
          {i === 0 ? "" : i === list.length - 1 ? " and " : ", "}
          <span className="review-agent">
            <AgentMark bot={t.bot} />
            {t.bot.name}
          </span>
        </Fragment>
      ))}
    </>
  );
}

/** "blog", "blog and triage", "blog, triage and muninn". */
function namesInWords(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

interface Props {
  /** "full" for New chat (/new): large, with recent agents. "compact" above the Inbox. */
  variant: "full" | "compact";
  /** Open the agent picker at once, to add agents: Groups' "Quick group" (DECISIONS 146). */
  startPicking?: boolean;
}

/**
 * Start a chat with any agents from one box, like the home screen of an AI
 * chat tool. The chips say who gets it: it starts on the suggested agent, and
 * every pick (Add, a recent agent, or @ in the message) adds one, up to ten.
 * A chip's own picker puts another agent in its place. Sending
 * holds the message like the thread composer. To one agent, it then opens that
 * thread; to several, it opens the message's own page (/sent/$batchId), where
 * each agent's answer comes in.
 */
export function Launcher({ variant, startPicking = false }: Props) {
  const snap = useSnapshot();
  const sends = useLauncherSends();
  const navigate = useNavigate();
  const [text, setText] = useDraft(DRAFT_KEY);
  // Files go with a message to agents (DECISIONS 133), from the clip, a paste or a drop.
  const att = useComposerFiles(DRAFT_KEY);
  const limitsOf = useAttachLimits();
  const { dragging, dropProps } = useFileDrop(att.add);
  // null: the suggested agent (the last one you wrote to); otherwise your picks (put back after Undo).
  // Above the Inbox it starts on Everyone: no agent, so Enter asks Semper (DECISIONS 050).
  const [picked, setPicked] = useState<string[] | null>(() => (variant === "full" ? (takePicks() ?? null) : []));
  const ask = useAskSemper();
  // With a model set up, Ask Semper answers in words from Semper's data (DECISIONS 159).
  const askModel = useAskModel();
  const modelAsk = useModelAsk();
  const modelOn = (askModel.data?.where ?? "") !== "";
  const [setupOpen, setSetupOpen] = useState(false);
  const [turnedOn, setTurnedOn] = useState(false);
  const resetAsk = () => {
    ask.reset();
    modelAsk.reset();
  };
  const [remembered] = useState(readLastAgent);
  const [picker, setPicker] = useState<Picker | null>(null);
  const [active, setActive] = useState(0);
  const root = useRef<HTMLFormElement>(null);
  const box = useRef<HTMLTextAreaElement>(null);
  const firstChip = useRef<HTMLButtonElement>(null);
  const caret = useRef<number | null>(null);
  // Where the caret was when the "@" was last read, and an "@" closed with Escape.
  const lastCaret = useRef<number | null>(null);
  const dismissed = useRef<number | null>(null);
  const listId = useId();
  const hintId = useId();
  const menuId = useId();
  // A mode the person chose in the mode menu or under an answer.
  const [chosenMode, setChosenMode] = useState<BoxMode | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [reviewOpen, setReviewOpen] = useState(false);
  const [left, toggleNote, keepAllNotes] = useLeftOut();
  const notesFor = useNotesFor();
  const hold = useHeldPin(sends.holdMs);
  // Suggestions the person added, and how many of them were taken off again (counted as misses).
  const [fromSuggest, setFromSuggest] = useState<ReadonlySet<string>>(new Set());
  const dropped = useRef(0);
  useAutosize(box, text);
  const listKey = useListKeys(box, text, setText);
  // Words handed over with "Send to…" to several agents wait here as citations (DECISIONS 210).
  const cites = useCitations(DRAFT_KEY);

  const targets = useMemo(() => (snap.data ? launchTargets(snap.data) : []), [snap.data]);
  const suggested = snap.data ? defaultTarget(targets, snap.data, remembered) : undefined;
  const chosen = useMemo(
    () => (picked === null ? (suggested ? [suggested] : []) : picked.flatMap((k) => targets.filter((t) => t.pickable && t.bot.botKey === k))),
    [picked, suggested, targets],
  );
  const keys = chosen.map((t) => t.bot.botKey);
  const full = picker?.mode !== "replace" && chosen.length >= MAX_TARGETS;
  const recents = useMemo(
    () => (variant === "full" && snap.data ? recentTargets(targets, snap.data, remembered, 4) : []),
    [variant, snap.data, targets, remembered],
  );

  // In the picker, an agent already on the list cannot be added twice.
  const options = useMemo(() => {
    if (!picker || full) return [];
    const taken = picker.mode === "add" ? new Set(keys) : new Set<string>();
    return rankTargets(targets, picker.query).map((t) => (taken.has(t.bot.botKey) ? { ...t, pickable: false, why: "Added" } : t));
    // keys comes from chosen.
  }, [picker, full, chosen, targets]);
  const current = options[active]?.pickable ? active : -1;

  // The mode comes from rules the person can see: a slash word, a mode they chose, else the chips.
  const { mode, text: body } = boxMode(text, chosen.length, chosenMode);
  // What a message to agents says: the quotes first, then the words. Quotes go only with a message.
  const quoted = withCitations(cites, body);
  // The mode the chips give. Only another mode shows as a chip (DECISIONS 120).
  const usual = defaultMode(chosen.length);
  const modeName = `Mode: ${MODE_WORDS[mode]}. Change mode`;
  const everyone = useMemo(() => snap.data?.everyone ?? [], [snap.data]);
  const reachable = everyone.filter(canGet).length;
  const heldReach = pickupsOf(snap.data?.bots ?? [], everyone.filter(canGet).map((m) => m.botKey));
  // The pinned notes each agent's next message carries (DECISIONS 110), with the ones left out of this send.
  const perAgent: Record<string, { text: string; noteIds: string[] }> = {};
  const noteUnion: Note[] = [];
  const noteWho = new Map<string, string[]>();
  if (mode === "send") {
    for (const t of chosen) {
      const mine = notesFor(t.bot.botKey);
      for (const n of mine) {
        if (!noteWho.has(n.id)) {
          noteUnion.push(n);
          noteWho.set(n.id, []);
        }
        noteWho.get(n.id)!.push(t.bot.name);
      }
      const going = mine.filter((n) => !left.has(n.id));
      perAgent[t.bot.botKey] = { text: withNotes(going, quoted), noteIds: going.map((n) => n.id) };
    }
  }
  const forWhom = new Map([...noteWho].filter(([, names]) => names.length < chosen.length).map(([id, names]) => [id, `For ${names.join(", ")}`]));
  const longest = Math.max(quoted.length, ...Object.values(perAgent).map((p) => p.text.length));
  const tooLong = longest > MAX_PROMPT;
  const fileWhy = filesWhy(mode, chosen, att.files, limitsOf);
  useLimitsAgain(mode === "send" && fileWhy !== "");
  const ready = readyAttachments(att.files);
  const canSend =
    (body !== "" || (mode === "send" && (att.files.length > 0 || cites.length > 0))) &&
    !fileWhy &&
    ready !== undefined &&
    !tooLong &&
    !hold.held &&
    (mode === "ask" || mode === "note" || (mode === "everyone" && reachable > 0 && reachable <= EVERYONE_CAP) || chosen.length > 0);
  const many = mode === "send" && chosen.length > 1;
  // Suggestions while the person types in Ask Semper: rules only, nothing added without a click.
  // They stay while agents added from them are in the chips, so a second one can be added too.
  const showSuggest = mode === "ask" || mode === "everyone" || (mode === "send" && keys.some((k) => fromSuggest.has(k)));
  const suggest = useSuggestTargets(body, showSuggest);
  const suggestions = body !== "" ? (suggest.data?.suggestions ?? []) : [];
  const suggestedAgents = suggestions.filter((x) => x.botKey !== "").map((x) => x.botKey);

  useEffect(() => {
    if (variant === "full") box.current?.focus();
  }, [variant]);

  // Put the caret back where the "@word" was, once the text without it is on screen.
  useLayoutEffect(() => {
    if (caret.current === null || !box.current) return;
    box.current.setSelectionRange(caret.current, caret.current);
    caret.current = null;
  }, [text]);

  // A click outside closes the picker.
  useEffect(() => {
    if (!picker) return;
    const onDown = (e: MouseEvent) => {
      if (root.current && e.target instanceof Node && !root.current.contains(e.target)) setPicker(null);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [picker]);

  // A click outside closes the mode menu; the mode stays as it was.
  useEffect(() => {
    if (!menuOpen) return;
    const onDown = (e: MouseEvent) => {
      const pick = root.current?.querySelector(".mode-pick");
      if (pick && e.target instanceof Node && !pick.contains(e.target)) setMenuOpen(false);
    };
    document.addEventListener("mousedown", onDown);
    return () => document.removeEventListener("mousedown", onDown);
  }, [menuOpen]);

  const openPicker = (next: Picker) => {
    setPicker(next);
    setActive(stepPickable(rankTargets(targets, next.query), -1, 1));
  };

  // Groups' "Quick group" opens New chat with the picker, to add agents to
  // the one you last wrote to (DECISIONS 146). Once, when the agents are known.
  const pickedAtStart = useRef(false);
  useEffect(() => {
    if (!startPicking || pickedAtStart.current || targets.length === 0) return;
    pickedAtStart.current = true;
    setPicker({ mode: "add", mention: false, query: "", start: 0, index: -1 });
    setActive(stepPickable(rankTargets(targets, ""), -1, 1));
  }, [startPicking, targets]);

  const pick = (t: LaunchTarget | undefined) => {
    if (!t?.pickable || !picker) return;
    const key = t.bot.botKey;
    // Add and "@" put the agent next to the ones there, the suggested one too.
    setPicked(picker.mode === "replace" ? replaceTarget(keys, picker.index, key) : addTarget(keys, key));
    if (picker.mention) {
      const next = dropMention(text, picker.start);
      caret.current = next.caret;
      setText(next.text);
    }
    setPicker(null);
    box.current?.focus();
  };

  const remove = (index: number) => {
    const key = keys.at(index);
    if (key && fromSuggest.has(key)) {
      dropped.current += 1;
      setFromSuggest((cur) => new Set([...cur].filter((k) => k !== key)));
    }
    setPicked(removeTarget(keys, index));
    setPicker(null);
  };

  /** Add on a suggestion: the agent joins the chips, and the box sends (the line says so). */
  const addSuggested = (botKey: string) => {
    setFromSuggest((cur) => new Set([...cur, botKey]));
    setPicked(addTarget(keys.length === 0 && picked === null ? [] : keys, botKey));
    setChosenMode(null);
    if (/^\/ask(\s|$)/i.test(text.trim())) setText(body);
    resetAsk();
    box.current?.focus();
  };

  /** Open on a suggested group: its page has the review a group send needs (DECISIONS 093). */
  const openGroup = (groupId: string) => {
    restoreDraft(groupDraftKey(groupId), body);
    setText("");
    void navigate({ to: "/group/$groupId", params: { groupId } });
  };

  /** Pins the text as a note after the hold: for the agents in the chips, else for everyone. */
  const pinNote = (agents: readonly string[]) => {
    const typed = text;
    hold.start(
      agents.length > 0 ? { text: body, scope: NoteScope.AGENTS, botKeys: [...agents] } : { text: body, scope: NoteScope.EVERYONE },
      () => restoreDraft(DRAFT_KEY, typed),
    );
    setText("");
    setChosenMode(null);
    resetAsk();
    setPicker(null);
  };

  /** Off a mode the box is not in by default: the chips decide again, and a slash word leaves the text. */
  const backToDefault = () => {
    setChosenMode(null);
    if (hasSlashWord(text)) setText(body);
    box.current?.focus();
  };

  const chooseMode = (m: BoxMode) => {
    setChosenMode(m);
    setMenuOpen(false);
    if (m === "send" && chosen.length === 0) openPicker({ mode: "add", mention: false, query: "", start: 0, index: -1 });
    else box.current?.focus();
  };

  /** Counts one send for the suggestion misses, then forgets what this text's suggestions were. */
  const counted = (pickedKeys: readonly string[]) => {
    countSend(suggestedAgents, pickedKeys, dropped.current);
    setFromSuggest(new Set());
    dropped.current = 0;
  };

  // The "@" trigger follows the caret: typing, deleting, clicking or arrowing out of the word.
  const followMention = (value: string, at: number) => {
    lastCaret.current = at;
    const m = mentionAt(value, at);
    if (!m) {
      dismissed.current = null;
      if (picker?.mention) setPicker(null);
      return;
    }
    // Escape closed this "@": it stays closed until you start another.
    if (dismissed.current === m.start) return;
    openPicker({ mode: "add", mention: true, query: m.query, start: m.start, index: -1 });
  };

  const moveIn = (e: KeyboardEvent, step: 1 | -1) => {
    e.preventDefault();
    setActive((i) => stepPickable(options, options[i]?.pickable ? i : -1, step));
  };

  const send = () => {
    if (!canSend) return;
    if (mode === "ask") {
      // Answered from Semper's own data, under the box. Nothing is sent to any agent.
      setSetupOpen(false);
      setTurnedOn(false);
      if (modelOn) {
        ask.reset();
        modelAsk.ask(body);
      } else {
        modelAsk.reset();
        ask.mutate(body);
      }
      setPicker(null);
      return;
    }
    if (mode === "note") {
      // Pinned after the hold. Nothing is sent to any agent now.
      pinNote(keys);
      return;
    }
    if (mode === "everyone") {
      // Every agent that can get messages, after the review.
      setReviewOpen(true);
      return;
    }
    counted(keys);
    keepAllNotes();
    const files = ready && ready.length > 0 ? { attachments: ready } : {};
    // Undo puts the quotes back as chips, apart from the words (DECISIONS 155, 210).
    const quotes = cites.length > 0 ? { citations: cites, draftText: body } : {};
    att.clear();
    clearCitations(DRAFT_KEY);
    if (chosen.length === 1) {
      const only = chosen[0]!;
      const own = perAgent[only.bot.botKey]!;
      if (own.noteIds.length > 0) sends.send(only.bot.botKey, own.text, undefined, { noteIds: own.noteIds, draftText: body, ...quotes, ...files });
      else sends.send(only.bot.botKey, quoted, undefined, { ...quotes, ...files });
      setText("");
      setPicker(null);
      setChosenMode(null);
      void navigate({ to: "/agent/$botKey", params: { botKey: only.bot.botKey } });
      return;
    }
    // Several agents: one hold and one Undo for all, then one send each. Their answers come in on one page.
    const batch = sends.sendMany(keys, quoted, DRAFT_KEY, { perAgent, draftText: body, ...quotes, ...files });
    setText("");
    setPicker(null);
    setChosenMode(null);
    void navigate({ to: "/sent/$batchId", params: { batchId: batch.id } });
  };

  /** Send on the everyone review: one hold and one Undo for all, then the message's own page. */
  const sendEveryone = (botKeys: string[], texts: Record<string, { text: string; noteIds: string[] }>) => {
    counted(botKeys);
    const batch = sends.sendMany(botKeys, body, DRAFT_KEY, { perAgent: texts, draftText: body });
    setReviewOpen(false);
    setText("");
    setChosenMode(null);
    void navigate({ to: "/sent/$batchId", params: { batchId: batch.id } });
  };

  const onBoxKey = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (picker?.mention) {
      if (e.key === "ArrowDown") return moveIn(e, 1);
      if (e.key === "ArrowUp") return moveIn(e, -1);
      if (e.key === "Enter" || e.key === "Tab") {
        e.preventDefault();
        pick(options[current]);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        dismissed.current = picker.start;
        setPicker(null);
        return;
      }
    }
    if (listKey(e)) return;
    // Backspace in an empty box takes the last agent off.
    if (e.key === "Backspace" && text === "" && chosen.length > 0) {
      e.preventDefault();
      remove(-1);
      return;
    }
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      send();
    }
  };

  /** Not what you meant: the question becomes a message, and the picker opens to choose who gets it. */
  const askAgents = () => {
    setText(body);
    resetAsk();
    openPicker({ mode: "add", mention: false, query: "", start: 0, index: -1 });
  };

  const onSearchKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown") return moveIn(e, 1);
    if (e.key === "ArrowUp") return moveIn(e, -1);
    if (e.key === "Enter") {
      e.preventDefault();
      pick(options[current]);
    } else if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      setPicker(null);
      box.current?.focus();
    }
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    send();
  };

  const activeId = current >= 0 ? `${listId}-${current}` : undefined;
  const only = chosen.length === 1 ? chosen[0] : undefined;
  // Under a rules answer: one quiet line that offers a model, or says why there is none here (the demo).
  const am = askModel.data;
  const modelOffer = !am ? undefined : setupOpen ? (
    <AskModelSetup
      model={am}
      onDone={(m) => {
        setSetupOpen(false);
        setTurnedOn(m.where !== "");
        box.current?.focus();
      }}
      onCancel={() => setSetupOpen(false)}
    />
  ) : turnedOn ? (
    <p className="ask-model-offer" role="status">
      A model answers from now on. Press Enter to ask again.
    </p>
  ) : modelOn ? undefined : !am.available ? (
    <p className="ask-model-offer">{am.whyNot}</p>
  ) : (
    <p className="ask-model-offer">
      Semper can also answer in words, with a model you choose.{" "}
      <button type="button" className="text-action" onClick={() => setSetupOpen(true)}>
        Set up a model
      </button>
    </p>
  );
  const label = only ? `Message ${only.bot.name}` : chosen.length > 1 ? `Message ${chosen.length} agents` : "Message an agent, or ask Semper";
  const placeholder = only
    ? `Message ${only.bot.name}, or type @ to pick an agent`
    : chosen.length > 1
      ? `Message ${chosen.length} agents, or type @ to add one`
      : "Ask Semper what agents did, or type @ to pick an agent";
  // With a model on, the line says who answers and where the question goes (DECISIONS 159).
  const line =
    mode === "ask" && modelOn && askModel.data
      ? askModelLine(askModel.data)
      : modeLine(
          mode,
          chosen.map((t) => ({ name: t.bot.name, provider: providerName(t.bot.provider), route: t.bot.route })),
          sends.holdMs,
          { everyone: reachable, held: heldReach },
        );

  return (
    <form
      ref={root}
      className="launcher"
      data-variant={variant}
      data-dragging={dragging || undefined}
      {...dropProps}
      onSubmit={onSubmit}
      onBlur={(e) => {
        if (picker && !(e.relatedTarget instanceof Node && root.current?.contains(e.relatedTarget))) setPicker(null);
      }}
    >
      <div className="launcher-box">
        {cites.length > 0 ? <CitationTray draftKey={DRAFT_KEY} citations={cites} /> : null}
        <AttachmentTray files={att.files} onRemove={att.remove} />
        <label htmlFor={LAUNCHER_ID} className="sr-only">
          {label}
        </label>
        <textarea
          id={LAUNCHER_ID}
          ref={box}
          rows={variant === "full" ? 3 : 1}
          value={text}
          placeholder={placeholder}
          aria-describedby={hintId}
          aria-controls={picker?.mention ? listId : undefined}
          aria-autocomplete="list"
          aria-activedescendant={picker?.mention ? activeId : undefined}
          onChange={(e) => {
            setText(e.target.value);
            followMention(e.target.value, e.target.selectionStart);
          }}
          onSelect={(e) => {
            // Only a caret that moved: React also fires this right after a key, with the text before it.
            const el = e.currentTarget;
            if (el.selectionStart !== el.selectionEnd || el.selectionStart === lastCaret.current) return;
            followMention(el.value, el.selectionStart);
          }}
          onKeyDown={onBoxKey}
          onFocus={() => picker && !picker.mention && setPicker(null)}
          onPaste={(e) => {
            const files = pastedFiles(e);
            if (files.length > 0) att.add(files);
          }}
        />
        <div className="launcher-bar">
          <div className="mode-pick">
            <button
              type="button"
              className="mode-button"
              aria-haspopup="menu"
              aria-expanded={menuOpen}
              aria-controls={menuOpen ? menuId : undefined}
              aria-label={modeName}
              title={modeName}
              onClick={() => setMenuOpen((o) => !o)}
            >
              <ModeGlyph />
            </button>
            {menuOpen ? (
              <ul
                className="mode-menu"
                id={menuId}
                role="menu"
                aria-label="Mode"
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.preventDefault();
                    e.stopPropagation();
                    setMenuOpen(false);
                    box.current?.focus();
                  }
                }}
              >
                {(["ask", "send", "note", "everyone"] as const).map((m) => (
                  <li key={m} role="none">
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={mode === m}
                      autoFocus={mode === m}
                      aria-labelledby={`${menuId}-${m}`}
                      aria-describedby={SLASH_WORDS[m] ? `${menuId}-${m}-slash` : undefined}
                      onClick={() => chooseMode(m)}
                    >
                      <span className="mode-item-name" id={`${menuId}-${m}`}>
                        {MODE_WORDS[m]}
                      </span>
                      {SLASH_WORDS[m] ? (
                        <span className="mode-slash" id={`${menuId}-${m}-slash`}>
                          {SLASH_WORDS[m]}
                        </span>
                      ) : null}
                    </button>
                  </li>
                ))}
              </ul>
            ) : null}
          </div>
          <AttachButton onPick={att.add} />
          {mode !== usual ? (
            <span className="mode-chip">
              <span className="mode-chip-name">{MODE_WORDS[mode]}</span>
              <button
                type="button"
                className="target-remove"
                aria-label={`Back to ${MODE_WORDS[usual]}`}
                title={`Back to ${MODE_WORDS[usual]}`}
                onClick={backToDefault}
              >
                ×
              </button>
            </span>
          ) : null}
          <div className="target-chips" role="group" aria-label="To" data-count={chosen.length}>
            {chosen.map((t, i) => (
              <span key={t.bot.botKey} className="target">
                <button
                  ref={i === 0 ? firstChip : undefined}
                  type="button"
                  className="target-chip"
                  aria-haspopup="listbox"
                  aria-expanded={picker?.mode === "replace" && picker.index === i}
                  aria-label={`To ${t.bot.name}. Pick another agent`}
                  onClick={() =>
                    picker?.mode === "replace" && picker.index === i
                      ? setPicker(null)
                      : openPicker({ mode: "replace", mention: false, query: "", start: 0, index: i })
                  }
                >
                  <TargetMark t={t} />
                  <span className="target-chip-name">{t.bot.name}</span>
                </button>
                {chosen.length > 1 ? (
                  <button type="button" className="target-remove" aria-label={`Remove ${t.bot.name}`} onClick={() => remove(i)}>
                    ×
                  </button>
                ) : null}
              </span>
            ))}
            {chosen.length === 0 ? (
              <button
                type="button"
                className="target-chip"
                aria-haspopup="listbox"
                aria-expanded={picker !== null && !picker.mention}
                aria-label="To everyone. Pick an agent"
                disabled={targets.length === 0}
                onClick={() => openPicker({ mode: "add", mention: false, query: "", start: 0, index: -1 })}
              >
                <span className="target-chip-name">Everyone</span>
              </button>
            ) : (
              <button
                type="button"
                className="target-add"
                aria-haspopup="listbox"
                aria-expanded={picker?.mode === "add" && !picker.mention}
                aria-label="Add an agent"
                disabled={chosen.length >= MAX_TARGETS}
                onClick={() =>
                  picker?.mode === "add" && !picker.mention ? setPicker(null) : openPicker({ mode: "add", mention: false, query: "", start: 0, index: -1 })
                }
              >
                Add
              </button>
            )}
          </div>
          <button
            type="submit"
            className={many ? "send send-many" : "send"}
            aria-label={many ? undefined : mode === "ask" ? "Ask Semper" : mode === "note" ? "Pin the note" : mode === "everyone" ? "Review the send to everyone" : "Send"}
            disabled={!canSend}
          >
            {many ? <span>Send to {chosen.length} agents</span> : null}
            <SendGlyph />
          </button>
        </div>

        {picker ? (
          <div className="picker" data-mode={picker.mention ? "mention" : "search"}>
            {!picker.mention && !full ? (
              <input
                className="picker-search"
                role="combobox"
                aria-expanded="true"
                aria-controls={listId}
                aria-activedescendant={activeId}
                aria-label="Find an agent"
                placeholder="Find an agent"
                autoFocus
                value={picker.query}
                onChange={(e) => openPicker({ ...picker, query: e.target.value })}
                onKeyDown={onSearchKey}
              />
            ) : null}
            <AgentOptions
              id={listId}
              options={options}
              current={current}
              onActive={setActive}
              onPick={pick}
              empty={pickerEmpty(full, targets.length, options.length)}
            />
          </div>
        ) : null}
      </div>

      {mode === "send" && chosen.length > 0 ? <NotesAdded notes={noteUnion} left={left} onToggle={toggleNote} forWhom={forWhom} /> : null}

      {many ? (
        <p className="launcher-review">
          To <AgentList list={chosen} />.{chosen.length >= MAX_TARGETS ? <span className="launcher-limit"> {LIMIT_WORDS}</span> : null}
        </p>
      ) : null}

      {tooLong ? (
        <p className="launcher-hint" id={hintId} role="alert">
          This is longer than {MAX_PROMPT.toLocaleString("en-US")} characters. Shorten it to send.
        </p>
      ) : att.notice || fileWhy ? (
        <p className="launcher-hint composer-hint-files" id={hintId} role="alert">
          {att.notice || fileWhy}
        </p>
      ) : (
        <>
          <p className="launcher-hint launcher-mode" id={hintId} data-mode={mode}>
            {line}
          </p>
          {variant === "full" ? <p className="launcher-hint">Shift+Enter for a new line. @ picks an agent. /ask asks Semper. /note pins a note.</p> : null}
        </>
      )}

      <NoteHoldLine hold={hold} holdMs={sends.holdMs} />

      {!ask.data && modelAsk.state.phase === "idle" && showSuggest ? (
        <Suggestions
          suggestions={suggestions}
          bots={snap.data?.bots ?? []}
          groups={snap.data?.groups ?? []}
          picked={keys}
          onAdd={addSuggested}
          onOpenGroup={openGroup}
        />
      ) : null}

      {modelAsk.state.phase !== "idle" ? (
        <ModelAnswer
          state={modelAsk.state}
          offer={modelOffer}
          onAskAgents={askAgents}
          onPinNote={() => pinNote([])}
          onEveryone={() => {
            resetAsk();
            setChosenMode("everyone");
            box.current?.focus();
          }}
        />
      ) : ask.error ? (
        <p className="launcher-hint" role="alert">
          Semper could not answer: {ask.error instanceof Error ? ask.error.message : "try again"}.
        </p>
      ) : ask.data ? (
        <AskAnswer
          answer={ask.data}
          modelLine={modelOffer}
          onAskAgents={askAgents}
          onPinNote={() => pinNote([])}
          onEveryone={() => {
            resetAsk();
            setChosenMode("everyone");
            box.current?.focus();
          }}
          suggestions={
            ask.data.understood ? undefined : (
              <Suggestions
                suggestions={suggestions}
                bots={snap.data?.bots ?? []}
                groups={snap.data?.groups ?? []}
                picked={keys}
                onAdd={addSuggested}
                onOpenGroup={openGroup}
              />
            )
          }
          noMatch={!ask.data.understood && suggest.isSuccess && suggestions.length === 0 ? (suggest.data?.note ?? "") : ""}
        />
      ) : null}

      {reviewOpen && snap.data ? (
        <EveryoneReview
          members={everyone}
          bots={snap.data.bots}
          runs={snap.data.recentRuns}
          text={body}
          notesFor={notesFor}
          suggested={suggestedAgents}
          onSend={sendEveryone}
          onPinInstead={() => {
            setReviewOpen(false);
            pinNote([]);
          }}
          onSendSuggested={(k) => {
            setReviewOpen(false);
            setChosenMode(null);
            setFromSuggest(new Set(k));
            setPicked([...k]);
            box.current?.focus();
          }}
          onClose={() => setReviewOpen(false)}
        />
      ) : null}

      {chosen.map((t) => (
        <ChoiceNotice key={t.bot.botKey} botKey={t.bot.botKey} botName={t.bot.name} answers />
      ))}

      {recents.length > 0 ? (
        <div className="launcher-recent" role="group" aria-label="Recent agents">
          <span className="launcher-recent-label">Recent</span>
          {recents.map((t) => (
            <button
              key={t.bot.botKey}
              type="button"
              className="recent-chip"
              aria-pressed={keys.includes(t.bot.botKey)}
              onClick={() => {
                const at = keys.indexOf(t.bot.botKey);
                setPicked(at === -1 ? addTarget(keys, t.bot.botKey) : removeTarget(keys, at));
                box.current?.focus();
              }}
            >
              <TargetMark t={t} />
              {t.bot.name}
            </button>
          ))}
        </div>
      ) : null}

      {variant === "full" && sends.batches.length > 0 ? (
        <ul className="launcher-sent" aria-label="Quick groups">
          {sends.batches.slice(0, 3).map((b) => {
            const names = b.botKeys.map((k) => snap.data?.bots.find((x) => x.botKey === k)?.name ?? k.split(":").pop() ?? k);
            return (
              <li key={b.id}>
                <Link to="/sent/$batchId" params={{ batchId: b.id }} className="launcher-sent-link">
                  <span className="launcher-sent-text">{b.text}</span>
                  <span className="launcher-sent-meta num">
                    To {namesInWords(names)}, {dayClock(new Date(b.at), new Date())}
                  </span>
                </Link>
              </li>
            );
          })}
        </ul>
      ) : null}
    </form>
  );
}
