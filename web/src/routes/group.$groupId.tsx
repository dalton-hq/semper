import { useEffect, useMemo, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { NoteScope, SendState, type Batch, type Bot, type Group, type Note, type SendStatus } from "../gen/semper/v1/semper_pb";
import { MAX_PROMPT, useAutosize, useListKeys } from "../components/Composer";
import { AttachButton, AttachmentTray, pastedFiles, useComposerFiles, useFileDrop } from "../components/Attachments";
import { limitsWords, readyAttachments } from "../lib/attachments";
import { GroupDetails } from "../components/GroupDetails";
import { UserText } from "../components/Cite";
import { SendGlyph } from "../components/Icons";
import { LightShape } from "../components/Light";
import { NoteHoldLine, useHeldPin } from "../components/NoteHold";
import { NotesAdded, useLeftOut } from "../components/NotesAdded";
import { NoteList, activeNotes } from "../components/PinnedNotes";
import { TopbarStar } from "../components/FavoriteStar";
import { Topbar } from "../components/Topbar";
import { useArchiveGroup, useAttachLimits, useGroupBatches, useLimitsAgain, useSnapshot } from "../lib/data";
import { providerName } from "../lib/proto";
import { restoreDraft, useDraft } from "../lib/drafts";
import { groupStateWords, sendable, sidebarGroups, skipped, withNote } from "../lib/groups";
import { plusWords, withNotes } from "../lib/notes";
import { pickupsOf, runWords } from "../lib/official";
import { useNotesFor } from "../lib/pinned";
import { toDate } from "../lib/proto";
import { useLauncherSends } from "../lib/sends";
import { NO_AGENTS, sidebarAgents } from "../lib/sidebar";
import { dayClock } from "../lib/time";
import { useNow } from "../lib/now";
import { suggestPrompt } from "../lib/suggest";
import { Suggested } from "../components/Suggested";
import { LoadError, Loading } from "./Loading";

/** /group/$groupId */
export function GroupRoute() {
  const { groupId } = useParams({ from: "/group/$groupId" });
  return <GroupScreen groupId={groupId} />;
}

/** Where a group's composer keeps its draft. */
export function groupDraftKey(groupId: string): string {
  return `group:${groupId}`;
}

/** How one send of a past message went, in a few words. */
function sendLine(s: SendStatus): string {
  switch (s.state) {
    case SendState.ACCEPTED:
      return "Sent";
    case SendState.HELD:
      return "Waits in Semper until it checks in.";
    case SendState.REJECTED:
      return s.error ? `Not sent: ${s.error.replace(/\.$/, "")}.` : "Not sent.";
    case SendState.UNKNOWN:
      return "Semper did not hear back. Look in its thread before sending again.";
    default:
      return "Sending";
  }
}

function PastMessage({ b, names, now }: { b: Batch; names: ReadonlyMap<string, string>; now: Date }) {
  const at = toDate(b.at);
  return (
    <li className="group-past" aria-label={`Message ${at ? dayClock(at, now) : ""}`}>
      <div className="msg msg-user">
        <div className="bubble">
          <UserText text={b.text} />
        </div>
      </div>
      <p className="group-past-when num">{at ? `Sent ${dayClock(at, now)}` : ""}</p>
      <ul className="group-past-sends" aria-label="Each agent">
        {b.sends.map((s) => (
          <li key={s.nonce || s.botKey} className="group-past-send">
            <span className="group-past-name">{names.get(s.botKey) ?? s.botKey.split(":").pop()}</span>
            <span className="group-past-state" data-tone={s.state === SendState.REJECTED ? "alert" : undefined}>
              {sendLine(s)}
            </span>
          </li>
        ))}
      </ul>
      <Link to="/sent/$batchId" params={{ batchId: b.id }} className="text-action">
        See the answers
      </Link>
    </li>
  );
}

/**
 * The composer of a group: who gets the message, each with a checkbox
 * (picked one by one), who is skipped and why, and the group's
 * note above the message. Sending holds it under one Undo on the
 * multi-agent page, like a message to several agents from New chat.
 */
function GroupComposer({ group, bots, names }: { group: Group; bots: readonly Bot[]; names: ReadonlyMap<string, string> }) {
  const sends = useLauncherSends();
  const navigate = useNavigate();
  const draftKey = groupDraftKey(group.id);
  const [text, setText] = useDraft(draftKey);
  const ready = useMemo(() => sendable(group), [group]);
  const skip = useMemo(() => skipped(group), [group]);
  const [left, setLeft] = useState<ReadonlySet<string>>(new Set());
  const [leaveNote, setLeaveNote] = useState(false);
  const [leftNotes, toggleNote, keepAllNotes] = useLeftOut();
  const notesFor = useNotesFor();
  const hold = useHeldPin(sends.holdMs);
  const box = useRef<HTMLTextAreaElement>(null);
  useAutosize(box, text);
  const listKey = useListKeys(box, text, setText);
  const picked = ready.filter((m) => !left.has(m.botKey)).map((m) => m.botKey);
  const runsOf = runWords(picked.length, pickupsOf(bots, picked));
  const body = text.trim();
  const nameOf = (k: string) => names.get(k) ?? k.split(":").pop() ?? k;
  // Each member's own text: its pinned notes, then the group's note, then the message (DECISIONS 110).
  const shared = withNote(group.note, body, leaveNote);
  const perAgent: Record<string, { text: string; noteIds: string[] }> = {};
  const union: Note[] = [];
  const who = new Map<string, string[]>();
  for (const m of ready) {
    const mine = notesFor(m.botKey);
    for (const n of mine) {
      if (!who.has(n.id)) {
        union.push(n);
        who.set(n.id, []);
      }
      who.get(n.id)!.push(nameOf(m.botKey));
    }
    const going = mine.filter((n) => !leftNotes.has(n.id));
    perAgent[m.botKey] = { text: withNotes(going, shared), noteIds: going.map((n) => n.id) };
  }
  const forWhom = new Map([...who].filter(([, ns]) => ns.length < ready.length).map(([id, ns]) => [id, `For ${ns.join(", ")}`]));
  const tooLong = picked.some((k) => (perAgent[k]?.text ?? shared).length > MAX_PROMPT);
  // Files go to every agent ticked, when each one's provider takes them (DECISIONS 133).
  const att = useComposerFiles(draftKey);
  const limitsOf = useAttachLimits();
  const { dragging, dropProps } = useFileDrop(att.add);
  const fileWhy =
    att.files.length === 0
      ? ""
      : ([...new Set(picked.map((k) => k.slice(0, Math.max(0, k.indexOf(":")))))]
          .map((p) => limitsWords(att.files, limitsOf(p), providerName(p)))
          .find((w) => w) ?? "");
  useLimitsAgain(fileWhy !== "");
  const files = readyAttachments(att.files);
  const canSend = picked.length > 0 && (body !== "" || att.files.length > 0) && !tooLong && !hold.held && !fileWhy && files !== undefined;

  const send = () => {
    if (!canSend) return;
    const batch = sends.sendMany(picked, shared, draftKey, {
      groupId: group.id,
      draftText: body,
      perAgent,
      ...(files && files.length > 0 ? { attachments: files } : {}),
    });
    att.clear();
    setText("");
    keepAllNotes();
    void navigate({ to: "/sent/$batchId", params: { batchId: batch.id } });
  };

  /**
   * Suggest tasks (DECISIONS 260): Semper's fixed words to each member ticked, in
   * the way each answers, with its notes and the group's note, under one Undo.
   */
  const suggest = () => {
    if (picked.length === 0 || hold.held) return;
    const each: Record<string, { text: string; noteIds: string[] }> = {};
    for (const k of picked) {
      const going = notesFor(k).filter((n) => !leftNotes.has(n.id));
      each[k] = { text: withNotes(going, withNote(group.note, suggestPrompt(k.slice(0, Math.max(0, k.indexOf(":")))), leaveNote)), noteIds: going.map((n) => n.id) };
    }
    const batch = sends.sendMany(picked, suggestPrompt(""), undefined, { groupId: group.id, perAgent: each, suggest: true });
    void navigate({ to: "/sent/$batchId", params: { batchId: batch.id } });
  };

  /** Pin as a note: the group's members each get it with the next message to them. Nothing is sent now. */
  const pin = () => {
    if (body === "" || hold.held) return;
    const typed = text;
    hold.start({ text: body, scope: NoteScope.GROUP, groupId: group.id }, () => restoreDraft(draftKey, typed));
    setText("");
  };
  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (listKey(e)) return;
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      send();
    }
  };
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    send();
  };
  const toggle = (k: string) =>
    setLeft((cur) => {
      const next = new Set(cur);
      if (next.has(k)) next.delete(k);
      else next.add(k);
      return next;
    });

  return (
    <form className="composer-form group-composer" onSubmit={onSubmit} {...dropProps} data-dragging={dragging || undefined}>
      <div className="group-review">
        <div className="group-review-who" role="group" aria-label="Who gets it">
          {ready.map((m) => (
            <label key={m.botKey} className="group-member-pick">
              <input type="checkbox" name={nameOf(m.botKey)} checked={!left.has(m.botKey)} onChange={() => toggle(m.botKey)} />
              {nameOf(m.botKey)}
              {(perAgent[m.botKey]?.noteIds.length ?? 0) > 0 && !left.has(m.botKey) ? (
                <span className="group-member-plus">{plusWords(perAgent[m.botKey]!.noteIds.length)}</span>
              ) : null}
            </label>
          ))}
        </div>
        {skip.length > 0 ? (
          <ul className="group-review-skipped" aria-label="Skipped">
            {skip.map((m) => (
              <li key={m.botKey}>
                {nameOf(m.botKey)}: {m.why}
              </li>
            ))}
          </ul>
        ) : null}
        {group.note.trim() ? (
          <div className="group-review-note">
            <label className="group-note-pick">
              <input type="checkbox" checked={!leaveNote} onChange={() => setLeaveNote((v) => !v)} />
              <span className="sr-only">Put the group's note above your message</span>
              <span aria-hidden="true">Group note</span>
            </label>
            <p className="group-review-note-text" data-off={leaveNote || undefined}>
              {group.note}
            </p>
          </div>
        ) : null}
        <NotesAdded notes={union} left={leftNotes} onToggle={toggleNote} forWhom={forWhom} />
      </div>
      {text === "" && att.files.length === 0 && picked.length > 0 ? (
        <div className="suggest-starter">
          <button type="button" className="suggest-chip" onClick={suggest} aria-describedby="group-suggest-cost">
            Suggest tasks
          </button>
          <span className="suggest-cost" id="group-suggest-cost">
            Asks {picked.length === 1 ? nameOf(picked[0]!) : `${picked.length} agents`} for ideas. {runsOf}
          </span>
        </div>
      ) : null}
      <div className="composer" data-files={att.files.length > 0 || undefined}>
        <AttachmentTray files={att.files} onRemove={att.remove} />
        <AttachButton onPick={att.add} />
        <label htmlFor="group-composer" className="sr-only">
          Message {group.name}
        </label>
        <textarea
          id="group-composer"
          ref={box}
          rows={1}
          value={text}
          placeholder={`Message ${group.name}`}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={onKeyDown}
          onPaste={(e) => {
            const pasted = pastedFiles(e);
            if (pasted.length > 0) att.add(pasted);
          }}
        />
        <button type="submit" className="send send-many" disabled={!canSend}>
          <span>Send to {picked.length}</span>
          <SendGlyph />
        </button>
      </div>
      <div className="group-pin">
        <button type="button" className="text-action" disabled={body === "" || hold.held} onClick={pin}>
          Pin as a note for {group.name}
        </button>
        <span className="composer-hint">0 runs now. Each member gets it with your next message to it.</span>
      </div>
      <NoteHoldLine hold={hold} holdMs={sends.holdMs} />
      {tooLong ? (
        <p className="composer-hint" role="alert">
          This is longer than {MAX_PROMPT.toLocaleString("en-US")} characters with the note. Shorten it to send.
        </p>
      ) : att.notice || fileWhy ? (
        <p className="composer-hint composer-hint-files" role="alert">
          {att.notice || fileWhy}
        </p>
      ) : picked.length === 0 ? (
        <p className="composer-hint">{ready.length === 0 ? "None of these agents can get messages now." : "Tick at least one agent."}</p>
      ) : (
        <p className="composer-hint">
          Each agent gets it on its own, in its own thread. {runsOf} You can undo it for a few seconds.
        </p>
      )}
    </form>
  );
}

/** A saved group: its light and state, the messages sent to it, and its composer. */
export function GroupScreen({ groupId }: { groupId: string }) {
  const snap = useSnapshot();
  const now = useNow();
  const batches = useGroupBatches(groupId);
  const restore = useArchiveGroup();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const agents = useMemo(() => (snap.data ? sidebarAgents(snap.data) : NO_AGENTS), [snap.data]);
  const row = useMemo(() => (snap.data ? sidebarGroups(snap.data, agents) : undefined), [snap.data, agents]);
  const scroll = useRef<HTMLDivElement>(null);
  // Braces: scrollTo can return a promise, and an effect may only return its cleanup.
  useEffect(() => {
    scroll.current?.scrollTo?.({ top: 0 });
  }, [groupId]);

  if (snap.isPending) return <Loading />;
  if (snap.isError || !snap.data) return <LoadError error={snap.error} />;
  const group = snap.data.groups.find((g) => g.id === groupId);
  const r = row ? [...row.active, ...row.archived].find((x) => x.group.id === groupId) : undefined;
  if (!group || !r) {
    return (
      <>
        <Topbar>
          <div className="topbar-name">
            <h1>Unknown group</h1>
          </div>
        </Topbar>
        <div className="state-line">
          <p>Semper does not have this group.</p>
          <p>
            <Link to="/groups/new">New group</Link>
          </p>
        </div>
      </>
    );
  }
  const names = new Map(snap.data.bots.map((b) => [b.botKey, b.name]));
  const list = batches.data ?? [];
  const groupNotes = activeNotes(snap.data, now).filter((n) => n.scope === NoteScope.GROUP && n.groupId === groupId);

  return (
    <>
      <Topbar
        actions={
          <>
            {group.archived ? null : <TopbarStar target={{ groupId: group.id }} name={group.name} />}
            <button type="button" className="button button-quiet" aria-expanded={detailsOpen} onClick={() => setDetailsOpen((o) => !o)}>
              Details
            </button>
          </>
        }
      >
        <div className="topbar-name">
          <span className="light-slot">
            <LightShape state={r.light} />
          </span>
          <h1>{group.name}</h1>
          <span className="topbar-state num" data-tone={r.needs > 0 ? "needs" : undefined}>
            {groupStateWords(r.count, r.needs)}
          </span>
        </div>
      </Topbar>
      <div className="thread-wrap">
        <div className="thread-col">
          <div className="view-scroll" ref={scroll}>
            <div className="column page">
              {groupNotes.length > 0 ? (
                <section className="group-notes" aria-labelledby="group-notes-title">
                  <h2 className="section-label" id="group-notes-title">
                    Pinned for {group.name}
                  </h2>
                  <NoteList notes={groupNotes} label={`Pinned for ${group.name}`} />
                </section>
              ) : null}
              <Suggested botKeys={group.members.map((m) => m.botKey)} showAgent />
              {list.length === 0 ? (
                <p className="calm">Nothing sent to {group.name} yet. A message here goes to each agent on its own, in its own thread.</p>
              ) : (
                <ol className="group-history" aria-label={`Sent to ${group.name}`}>
                  {list.map((b) => (
                    <PastMessage key={b.id} b={b} names={names} now={now} />
                  ))}
                </ol>
              )}
            </div>
          </div>
          <div className="composer-wrap">
            <div className="column">
              {group.archived ? (
                <div className="group-archived">
                  <p className="composer-hint">Archived. Restore it to send to it.</p>
                  <button type="button" className="button" disabled={restore.isPending} onClick={() => restore.mutate({ groupId, archived: false })}>
                    Restore
                  </button>
                </div>
              ) : (
                <GroupComposer key={group.id} group={group} bots={snap.data.bots} names={names} />
              )}
            </div>
          </div>
        </div>
        {detailsOpen ? <GroupDetails group={group} agents={agents} onClose={() => setDetailsOpen(false)} /> : null}
      </div>
    </>
  );
}
