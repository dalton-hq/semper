import { createContext, useContext, useEffect, useMemo, useRef, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { create } from "@bufbuild/protobuf";
import {
  BotHealth,
  InterruptKind,
  InterruptState,
  KeepGoingStepKind,
  MessageRole,
  ReceiptStatus,
  RunState,
  TimeSource,
  AskSchema,
  type Ask,
  type Bot,
  type Duty,
  type Artifact,
  type HandedOff,
  type Interrupt,
  type Message,
  type Run,
} from "../gen/semper/v1/semper_pb";
import { SEMPER_PROVIDER } from "../lib/bots";
import { LOCAL_PROVIDER } from "../lib/ownBots";
import { useHookNames, useRunReads, useSiteIconsOn, useSnapshot, useThreadRuns } from "../lib/data";
import { sentByKeepGoing } from "../lib/keepGoing";
import { cardsShown, renderBotText } from "../lib/markdown";
import { useCountdownClock, useNow } from "../lib/now";
import { hasLanded, sendWords, type PendingSend } from "../lib/pending";
import { MessageFiles } from "./Attachments";
import { UserText } from "./Cite";
import { citeAttrs, flushMark, type CiteSource } from "../lib/citeDom";
import { interruptFor } from "../lib/asks";
import { providerName, toDate } from "../lib/proto";
import { runCards, runDuration, runLight } from "../lib/runs";
import { buildThread, checkinWords, firstLine, isInferred, isQuiet, runStateWords, readsAsChat, saidByHandedLines, triggerWords, underHead, type RunItem, type ThreadItem } from "../lib/thread";
import { ago, clock, dayClock, dayWords, sameDay } from "../lib/time";
import { fromSchedule, viaShown, viaWords } from "../lib/via";
import { authorOf, authorShown, fromAgent } from "../lib/groupchat";
import { citeWords } from "../lib/citations";
import { membersOf } from "../lib/members";
import { AgentMark } from "./AgentMark";
import { LightShape } from "./Light";
import { AskRecord } from "./AskCard";
import { MessageActions } from "./MessageActions";
import { NewOwnBot } from "./NewOwnBot";
import { RunCards } from "./RunCards";
import { RateRun } from "./Verbs";
import { answersApproval, deepLink, heldLine, isReported } from "../lib/official";
import { handedLine } from "../lib/reach";
import { isAway } from "../lib/agents";
import { nextRunWords, runWork, starterLabel } from "../lib/work";
import { RunWorkLine } from "./RunWork";
import { providerOf } from "../lib/handoff";
import { handedOffBy, messageSource, runSource, sourceKey } from "../lib/sendTo";
import { HandedOverLine, SendBack, SendToButton, SentToLine, handedFrom } from "./SendTo";

/** The composer's textarea, so "Reply" on a question or a message can focus it. */
export const COMPOSER_ID = "composer-input";

const SCROLLER_ID = "thread-scroll";

/** Brings the newest message into view (the thread scrolls in reverse: 0 is the bottom). */
export function scrollThreadToEnd(): void {
  const el = document.getElementById(SCROLLER_ID);
  if (el) el.scrollTop = 0;
}

export function runAnchor(runId: string): string {
  return `run-${runId}`;
}

export function askAnchor(entryId: string): string {
  return `ask-${entryId}`;
}

/** A message's element, for Reply to show it (DECISIONS 193). */
export function messageAnchor(entryId: string): string {
  return `msg-${entryId}`;
}

/** Brings a message into view when it is on screen. False when it is not. */
export function showMessage(entryId: string): boolean {
  const el = document.getElementById(messageAnchor(entryId));
  if (!el) return false;
  el.scrollIntoView?.({ block: "center" });
  return true;
}

/**
 * What Reply needs from the thread: whether the agent can get a message, and
 * the loaded messages by id. And what each run handed to other agents, by the
 * place it came from (lib/sendTo), for "Sent to triage" (DECISIONS 210).
 */
interface Replying {
  canReply: boolean;
  byId: ReadonlyMap<string, Message>;
  handed: ReadonlyMap<string, ReadonlyMap<string, HandedOff[]>>;
  /** The box under this thread: where Reply and Cite put words. The agent's, or its chat's (DECISIONS 334). */
  boxKey: string;
}

const ReplyingContext = createContext<Replying>({ canReply: false, byId: new Map(), handed: new Map(), boxKey: "" });

/** Where words from this place in a run went, if anywhere. */
function useHanded(runId: string, key: string): HandedOff[] | undefined {
  return useContext(ReplyingContext).handed.get(runId)?.get(key);
}

/** "Sent to triage" under a message or an ask that was handed over. */
function SentFrom({ runId, place }: { runId: string; place: string }) {
  return <SentToLine list={useHanded(runId, place)} />;
}

function Time({ m }: { m: Message }) {
  const at = toDate(m.at);
  if (!at) return null;
  return (
    <time className="msg-time num" dateTime={at.toISOString()}>
      {clock(at)}
      {/* A message that waited in Semper was written here: its time is exact. */}
      {m.atSource === TimeSource.SEEN && !m.held && !m.handedAt ? ", time Semper saw it" : ""}
    </time>
  );
}

/** Bot text as markdown. `cards`: links the run shows as cards, so a paragraph that is only one of them is left out. */
function Prose({ text, cards, cite }: { text: string; cards?: readonly string[]; cite?: CiteSource }) {
  const siteIcons = useSiteIconsOn();
  return <div className="prose" {...citeAttrs(cite)} dangerouslySetInnerHTML={{ __html: renderBotText(text, { cards, siteIcons }) }} />;
}

function QuietRow({ m, reported }: { m: Message; reported?: boolean }) {
  // Keep going's own line (DECISIONS 288): why it rested, paused or stopped.
  const label = m.keepGoing === KeepGoingStepKind.NOTE ? "Keep going" : m.role === MessageRole.SYSTEM ? "Note" : "Other entry";
  const text = m.text || "This entry has no text. Semper keeps it as it came.";
  return (
    <details className="msg msg-quiet">
      <summary>
        <span className="msg-quiet-text">
          {label}: {firstLine(m.text) || "no text"}
        </span>
        <Time m={m} />
      </summary>
      {reported ? <ReportedText text={text} /> : <Prose text={text} />}
    </details>
  );
}

/** What a schedule asked (DECISIONS 322): often pages of setup words, so it is folded, and never drawn as yours. */
function SchedulePrompt({ m, item }: { m: Message; item: RunItem }) {
  const name = item.run.startedBy?.name.trim();
  return (
    <details className="msg msg-quiet" id={m.entryId ? messageAnchor(m.entryId) : undefined}>
      <summary>
        <span className="msg-quiet-text">{name ? `What the job ${name} was asked` : "What the job was asked"}</span>
        <Time m={m} />
      </summary>
      <Prose text={m.text || "This entry has no text. Semper keeps it as it came."} />
    </details>
  );
}

/**
 * What an agent that reports to Semper wrote (DECISIONS 175): its own word,
 * untrusted, so it shows as text: no markdown, no links made from it. What
 * the person's own script printed shows the same way, as it was printed.
 */
function ReportedText({ text, cite }: { text: string; cite?: CiteSource }) {
  return (
    <p className="reported-text" {...citeAttrs(cite)}>
      {text}
    </p>
  );
}

/**
 * Under the person's message to an agent that reports to Semper, while it
 * waits in Semper: when it goes, and Grok Bot's own link to send it now
 * when Semper knows the agent's id there and the text fits, and stands alone.
 */
function HeldLine({ m, botName, appBotId, inChat }: { m: Message; botName: string; appBotId?: string; inChat: boolean }) {
  const link = appBotId && !answersApproval(m.replyToEntryId) ? deepLink(appBotId, m.text) : undefined;
  return (
    <p className="msg-held">
      <span>{heldLine(botName, inChat)}</span>
      {link ? (
        <a className="text-action" href={link}>
          Send it now in Grok Bot
        </a>
      ) : null}
    </p>
  );
}

/**
 * Under the person's message once the agent picked it up from Semper
 * (DECISIONS 300): to whom, and when. Handed over once.
 */
function HandedLine({ m, botName }: { m: Message; botName: string }) {
  const now = useNow();
  const at = toDate(m.handedAt);
  if (!at) return null;
  return (
    <p className="msg-held">
      <span>{handedLine(botName, at, now)}</span>
    </p>
  );
}

interface MessageProps {
  m: Message;
  /** Say where it came from ("via Telegram"): the run's first message from a surface (lib/via). */
  showVia?: boolean;
  /** Name who wrote it: the first message of a member's turn in a group chat (lib/groupchat). */
  showAuthor?: boolean;
  item: RunItem;
  botKey: string;
  botName: string;
  /** The agent's open asks (snapshot), to answer from the card. */
  interrupts: readonly Interrupt[];
  /** "Grok Bot". */
  provider: string;
  /** The run's cards (cardsShown): a paragraph that is only one of their links is left out. */
  cards: readonly string[];
  /** An agent that reports to Semper: its words are text, and a message to it may wait in Semper (DECISIONS 175). */
  reported?: boolean;
  /** Its id in Grok Bot, from its share link, for "Send it now in Grok Bot". */
  appBotId?: string;
  /** Whose word its messages are, said under each where the run's head does not say it (DECISIONS 335). */
  ownWord?: string;
  /** An agent of the person's own on this computer: its words read like any agent's (DECISIONS 353). */
  prose?: boolean;
  /** What the person wrote in this thread, so a check-in does not say it again. */
  yours: readonly string[];
}

/** An agent message as a place to cite from (DECISIONS 155): its words go to this thread's draft. Not for an entry without an id. */
function citeOf(m: Message, item: RunItem, boxKey: string): CiteSource | undefined {
  if (!m.entryId) return undefined;
  return { id: `m:${m.entryId}`, key: boxKey, runId: item.run.id, author: m.author.trim() || undefined, authorBotKey: m.authorBotKey || undefined };
}

/** The ask a message carries: the daemon's, or one made from an older approval card (no actions: Semper says where to answer). */
function messageAsk(m: Message): Ask | undefined {
  if (m.ask) return m.ask;
  if (!m.approval) return undefined;
  return create(AskSchema, {
    kind: m.approval.approvalKind,
    entryId: m.entryId,
    prompt: m.role === MessageRole.APPROVAL ? m.text : "",
    details: m.approval.details,
    truncated: m.approval.truncated,
    status: m.approval.status,
  });
}

function MessageAsk({ m, item, interrupts, provider, ask, text }: MessageProps & { ask: Ask; text?: string }) {
  // The interrupt that holds this ask; for an older card, the run's open ask.
  const interrupt =
    interruptFor(interrupts, ask.entryId) ??
    (item.askEntryId === m.entryId ? interrupts.find((i) => i.runId === item.run.id && i.kind === InterruptKind.APPROVAL) : undefined);
  const { byId, boxKey } = useContext(ReplyingContext);
  const handed = m.entryId !== "" && [...byId.values()].some((x) => x.replyToEntryId === m.entryId && x.handedAt !== undefined);
  return (
    <>
      <AskRecord
        ask={ask}
        interrupt={interrupt}
        provider={provider}
        text={text ? <Prose text={text} cite={citeOf(m, item, boxKey)} /> : undefined}
        anchor={askAnchor(m.entryId)}
        handed={handed}
      />
      {m.entryId ? <SentFrom runId={item.run.id} place={sourceKey("ask", m.entryId)} /> : null}
    </>
  );
}

/** A quiet line under a message: the surface it came through. */
/** Who sent a message a hook sent: never you, so it says which hook (DECISIONS 218). */
function HookLine({ hookId }: { hookId: string }) {
  const names = useHookNames();
  const name = names.get(hookId);
  return <p className="msg-via">{name ? `Started by hook: ${name}` : "Started by a hook"}</p>;
}

function Via({ m, show }: { m: Message; show?: boolean }) {
  const words = show ? viaWords(m.via) : "";
  return words ? <p className="msg-via">{words}</p> : null;
}

/**
 * Who wrote a reply in a group chat (DECISIONS 124, 146): the member's mark
 * and name over its words, once per turn, a link to that agent when Semper
 * lists it. The name is the agent's name in Semper; one it wrote under
 * before a rename follows, quietly. Untrusted text.
 */
function Author({ m, to }: { m: Message; /** The agent it was sent to, for a message from another agent. */ to?: string }) {
  const snap = useSnapshot();
  const roster = snap.data?.bots ?? [];
  const a = authorOf(m, roster);
  if (!a) return null;
  const mark = a.bot ? <AgentMark bot={a.bot} members={membersOf(a.bot, roster)} /> : null;
  return (
    <p className="msg-author">
      {a.linked && a.bot ? (
        <Link to="/agent/$botKey" params={{ botKey: a.bot.botKey }} className="msg-author-who">
          {mark}
          <span className="msg-author-name">{a.name}</span>
        </Link>
      ) : (
        <span className="msg-author-who">
          {mark}
          <span className="msg-author-name">{a.name}</span>
        </span>
      )}
      {a.wroteAs ? <span className="msg-author-as">as {a.wroteAs}</span> : null}
      {to ? <span className="msg-author-as">to {to}</span> : null}
    </p>
  );
}

/** Who wrote a message, by name, as Reply says it: "you", the member in a group chat, or the agent. */
function useWriter(): (m: Message, botName: string) => string {
  const snap = useSnapshot();
  const roster = snap.data?.bots;
  return (m, botName) => {
    if (m.role === MessageRole.USER && !fromAgent(m)) return "you";
    return authorOf(m, roster ?? [])?.name || m.author.trim() || botName;
  };
}

/**
 * A message's Reply and More (DECISIONS 193, 194). Reply aims this agent's
 * composer at it: the send answers it, linked where the provider can, quoted
 * where it cannot, and always quoted for a message you sent.
 */
function Actions({ m, item, botKey, botName, appBotId, mine = false }: { m: Message; item: RunItem; botKey: string; botName: string; appBotId?: string; mine?: boolean }) {
  const { canReply, boxKey } = useContext(ReplyingContext);
  const writer = useWriter();
  const author = writer(m, botName);
  const sendTo = mine || !m.entryId ? undefined : messageSource({ botKey, name: botName, provider: providerOf(botKey) }, m, item.run.id, author);
  return (
    <MessageActions
      m={m}
      runId={item.run.id}
      botKey={botKey}
      boxKey={boxKey || botKey}
      botName={botName}
      author={author}
      canReply={canReply}
      mine={mine}
      cite={mine ? undefined : citeOf(m, item, boxKey || botKey)}
      appBotId={appBotId}
      sendTo={sendTo}
    />
  );
}

/** Over a message you sent that answers one: which, its first words, a click away. */
function ReplyLine({ entryId, botName }: { entryId: string; botName: string }) {
  const { byId } = useContext(ReplyingContext);
  const writer = useWriter();
  if (!entryId) return null;
  const to = byId.get(entryId);
  if (!to) return <p className="msg-reply-to">In reply to an earlier message</p>;
  const words = citeWords(firstLine(to.text) || to.text, 60);
  return (
    <p className="msg-reply-to">
      <button type="button" className="msg-reply-to-show" onClick={() => showMessage(entryId)}>
        In reply to {writer(to, botName)}: {words}
      </button>
    </p>
  );
}

/** Where a message sits in its member's turn, for the spacing: "start" when it names the member, "more" after. */
function turn(m: Message, showAuthor: boolean | undefined): "start" | "more" | undefined {
  if (showAuthor) return "start";
  return m.author || m.authorBotKey ? "more" : undefined;
}

/** The text a message shows in the thread's flow, if any: what its links are seen in. */
function flowText(m: Message): string {
  if (m.role === MessageRole.USER && !fromAgent(m)) return "";
  const ask = messageAsk(m);
  // An ask's own text shows once it is answered; a quiet row shows only when opened.
  if (ask && m.role === MessageRole.APPROVAL) return "";
  if (isQuiet(m) && !ask) return "";
  return m.text;
}

/**
 * What the person asked the agent for in its own app, as the agent told
 * Semper at its check-in (DECISIONS 335): a bubble like theirs, that says
 * whose word it is. What it called the run follows, quietly.
 */
function AskedInApp({ m, provider, botName, own }: { m: Message; provider: string; botName: string; /** The person's own bot on this computer. */ own?: boolean }) {
  return (
    <>
      <div className="msg msg-user" data-asked="" id={m.entryId ? messageAnchor(m.entryId) : undefined}>
        <div className="bubble">
          <UserText text={m.asked} />
        </div>
        <p className="msg-via">
          {own ? `You asked ${botName}, as it tells it` : `You asked in ${provider}, as ${botName} tells it`}
        </p>
        <div className="msg-meta">
          <Time m={m} />
        </div>
      </div>
      <CheckedInAs words={checkinWords(m, true, [m.asked]) ?? m.text} />
    </>
  );
}

/** What an agent called the run at its check-in: a quiet line, never read as a message to you. */
function CheckedInAs({ words, id }: { words: string; id?: string }) {
  return words ? (
    <p className="msg-via msg-checkin" id={id}>
      {words}
    </p>
  ) : null;
}

function MessageView(props: MessageProps) {
  const { m } = props;
  const box = useContext(ReplyingContext).boxKey || props.botKey;
  if (fromAgent(m)) {
    // Another agent talking to this one (DECISIONS 192): its look and name, always,
    // and its words read like any agent's. Not a bubble from you.
    return (
      <div className="msg msg-bot msg-peer" data-turn="start" id={m.entryId ? messageAnchor(m.entryId) : undefined}>
        <Author m={m} to={props.botName} />
        <MessageFiles files={m.attachments} />
        {m.text ? <Prose text={m.text} cite={citeOf(m, props.item, box)} /> : null}
        <Via m={m} show={props.showVia} />
        <div className="msg-meta">
          <Time m={m} />
        </div>
        <SentFrom runId={props.item.run.id} place={sourceKey("message", m.entryId)} />
        <Actions m={m} item={props.item} botKey={props.botKey} botName={props.botName} appBotId={props.appBotId} />
      </div>
    );
  }
  if (fromSchedule(m, props.item.run, props.item.messages?.[0]?.entryId === m.entryId)) return <SchedulePrompt m={m} item={props.item} />;
  if (m.role === MessageRole.USER) {
    return (
      <div className="msg msg-user" id={m.entryId ? messageAnchor(m.entryId) : undefined}>
        <HandedOverLine from={m.handoffs} />
        <ReplyLine entryId={m.replyToEntryId} botName={props.botName} />
        <MessageFiles files={m.attachments} />
        {m.text || m.attachments.length === 0 ? (
          <div className="bubble">
            <UserText text={m.text} />
          </div>
        ) : null}
        <Via m={m} show={props.showVia} />
        {m.hookId ? <HookLine hookId={m.hookId} /> : null}
        {sentByKeepGoing(m.keepGoing) ? <p className="msg-via">{sentByKeepGoing(m.keepGoing)}</p> : null}
        <div className="msg-meta">
          <Time m={m} />
          {/* Not on a message still waiting in Semper: it is not with the agent yet. */}
          {m.held ? null : <Actions m={m} item={props.item} botKey={props.botKey} botName={props.botName} appBotId={props.appBotId} mine />}
        </div>
        {m.held ? <HeldLine m={m} botName={props.botName} appBotId={props.appBotId} inChat={props.item.run.chatId !== ""} /> : <HandedLine m={m} botName={props.botName} />}
      </div>
    );
  }
  if (m.asked) return <AskedInApp m={m} provider={props.provider} botName={props.botName} own={props.prose} />;
  const checkin = checkinWords(m, props.reported === true, props.yours);
  if (checkin !== undefined) return <CheckedInAs words={checkin} id={m.entryId ? messageAnchor(m.entryId) : undefined} />;
  const ask = messageAsk(m);
  const author = props.showAuthor ? <Author m={m} /> : null;
  if (ask && m.role === MessageRole.APPROVAL) {
    return (
      <>
        {author ? <div className="msg msg-bot msg-asker" data-turn="start">{author}</div> : null}
        <MessageAsk {...props} ask={ask} text={m.text} />
      </>
    );
  }
  if (isQuiet(m) && !ask) {
    return (
      <>
        <QuietRow m={m} reported={props.reported} />
        {/* A task suggested for another agent, once you sent it there (DECISIONS 307). */}
        <SentFrom runId={props.item.run.id} place={sourceKey("message", m.entryId)} />
      </>
    );
  }
  if (props.reported) {
    return (
      <>
        {m.text ? (
          <div className="msg msg-bot">
            {props.prose ? (
              <Prose text={m.text} cards={props.cards} cite={citeOf(m, props.item, box)} />
            ) : (
              <ReportedText text={m.text} cite={citeOf(m, props.item, box)} />
            )}
            <div className="msg-meta">
              <Time m={m} />
              {props.ownWord ? (
                <span title={props.ownWord}>
                  reported<span className="sr-only">. {props.ownWord}</span>
                </span>
              ) : null}
            </div>
            <SentFrom runId={props.item.run.id} place={sourceKey("message", m.entryId)} />
            <Actions m={m} item={props.item} botKey={props.botKey} botName={props.botName} appBotId={props.appBotId} />
          </div>
        ) : null}
        {ask ? <MessageAsk {...props} ask={ask} /> : null}
      </>
    );
  }
  return (
    <>
      {author && !m.text ? <div className="msg msg-bot msg-asker" data-turn="start">{author}</div> : null}
      {m.text ? (
        <div className="msg msg-bot" data-turn={turn(m, props.showAuthor)} id={m.entryId ? messageAnchor(m.entryId) : undefined}>
          {author}
          <Prose text={m.text} cards={props.cards} cite={citeOf(m, props.item, box)} />
          <Via m={m} show={props.showVia} />
          <div className="msg-meta">
            <Time m={m} />
          </div>
          <SentFrom runId={props.item.run.id} place={sourceKey("message", m.entryId)} />
          <Actions m={m} item={props.item} botKey={props.botKey} botName={props.botName} appBotId={props.appBotId} />
        </div>
      ) : null}
      {ask ? <MessageAsk {...props} ask={ask} /> : null}
    </>
  );
}

function tone(run: Run): "needs" | "alert" | undefined {
  if (run.state === RunState.WAITING_HUMAN) return "needs";
  if (run.state === RunState.FAILED) return "alert";
  return undefined;
}

/** The end of a run: the question it left you, what it made, a report that could not be read. */
function RunFooter({
  run,
  artifacts,
  reported,
  question,
  botName,
}: {
  run: Run;
  artifacts: readonly Artifact[];
  reported: boolean;
  question: Interrupt | undefined;
  botName: string;
}) {
  const r = run.receipt;
  const needs = r?.needs || (r?.status === ReceiptStatus.BLOCKED ? "" : undefined);
  return (
    <>
      {needs !== undefined ? (
        <div className="card" data-tone={question ? "needs" : undefined} data-answered={question ? undefined : true}>
          <p className="card-head">
            {question ? <LightShape state="needs" /> : null}
            <span>{question ? "Needs you: it asks" : "It asked"}</span>
          </p>
          <p className="card-title">{needs || "It is blocked and did not say why."}</p>
          {question ? (
            <div className="card-actions">
              <button type="button" className="button button-primary" onClick={() => document.getElementById(COMPOSER_ID)?.focus()}>
                Reply
              </button>
              <span className="card-note">Your reply goes to {botName} and answers this.</span>
            </div>
          ) : null}
        </div>
      ) : null}
      <RunCards artifacts={artifacts} reported={reported} />
      {run.receiptError ? (
        <p className="card-note" role="note">
          The report could not be read: {run.receiptError.replace(/\.$/, "")}.
        </p>
      ) : null}
    </>
  );
}

export function ThreadReadError({ message, retry }: { message: string; retry: () => void }) {
  return (
    <p className="thread-error" role="alert">
      <span>{message}</span>
      <button type="button" className="button" onClick={() => retry()}>
        Retry
      </button>
    </p>
  );
}

interface RunBlockProps {
  item: RunItem;
  retryRead?: () => void;
  now: Date;
  focused: boolean;
  question?: Interrupt;
  botKey: string;
  botName: string;
  interrupts: readonly Interrupt[];
  provider: string;
  /** An agent that reports to Semper (DECISIONS 175). */
  reported?: boolean;
  /** The person's own command, which reports and reads nothing (DECISIONS 353). */
  script?: boolean;
  appBotId?: string;
}

function RunBlock({ item, retryRead, now, focused, question, botKey, botName, interrupts, provider, reported, script, appBotId }: RunBlockProps) {
  const { run, messages } = item;
  const vias = useMemo(() => viaShown(messages ?? []), [messages]);
  const authors = useMemo(() => authorShown(messages ?? []), [messages]);
  // Nothing shows twice: a link the text shows is not a card again, and a card's link is not a paragraph again.
  // Until the messages load, only a report's card with a title shows: any other is most likely in them.
  // Whether the cards are the report's own (DECISIONS 169): not the reported prop, an agent that reports to Semper.
  const fromReport = useMemo(() => runCards(run).reported, [run]);
  const artifacts = useMemo(() => {
    const { cards, reported } = runCards(run);
    if (messages === undefined) return reported ? cards.filter((a) => a.title.trim() !== "") : [];
    return cardsShown(cards, messages.map(flowText), reported);
  }, [run, messages]);
  const cardUrls = useMemo(() => artifacts.map((a) => a.url), [artifacts]);
  // Its tool calls fold into one line under the divider (DECISIONS 215): the notes it holds leave the flow.
  const work = useMemo(() => (messages ? runWork(run, messages) : undefined), [run, messages]);
  const { byId, boxKey } = useContext(ReplyingContext);
  // Somebody asked, and its report answers (DECISIONS 335): it shows where it was said, not over the question.
  // Semper runs its own bots, so all they said is here in full: their head says nothing twice, and nothing is inferred (DECISIONS 345).
  const own = providerOf(botKey) === SEMPER_PROVIDER;
  const talk = own || readsAsChat(run, messages, reported === true);
  const flow = useMemo(
    () =>
      messages
        ?.filter((m) => !work?.folded.has(m.entryId) && !saidByHandedLines(m, byId.values()))
        .flatMap((m) => {
          const rest = talk ? undefined : underHead(m, run, reported === true, script);
          return rest === undefined ? [m] : rest === "" ? [] : [{ ...m, text: rest }];
        }),
    [work, messages, byId, run, reported, script, talk],
  );
  // What started it, when Semper could match it (DECISIONS 216); a hook says which (DECISIONS 218).
  const hookNames = useHookNames();
  const trigger = starterLabel(run, triggerWords(run.trigger, reported, script), hookNames);
  const opened = toDate(run.openedAt);
  const when = opened ? clock(opened) : "";
  // A run under a minute says nothing about its length.
  const took = (toDate(run.closedAt)?.getTime() ?? 0) - (opened?.getTime() ?? 0) >= 60_000 ? runDuration(run) : "";
  const stateWords = runStateWords(run);
  const inferred = !own && !reported && (isInferred(run) || !run.summary);
  const label = `${trigger}, ${opened ? dayClock(opened, now) : ""}, ${stateWords}`;
  // A run hands over its report and what it made; a run with neither, its messages one by one.
  const handable = run.summary.trim() !== "" || run.receipt?.needs.trim() || runCards(run).cards.length > 0;
  const source = useMemo(() => runSource({ botKey, name: botName, provider: providerOf(botKey) }, run), [botKey, botName, run]);
  const allHanded = useContext(ReplyingContext).handed;
  const handed = allHanded.get(run.id);
  const answers = useMemo(() => new Set([...allHanded.values()].flatMap((m) => [...m.values()].flat()).flatMap((h) => (h.toRunId ? [h.toRunId] : []))), [allHanded]);
  const outputsSent = [...(handed ?? [])].filter(([k]) => k.startsWith("output:"));
  const ownWord = `The agent reported this itself. Semper does not read ${providerName(providerOf(botKey))}.`;
  // The person's own bots need no such note: they know whose word it is.
  const local = providerOf(botKey) === LOCAL_PROVIDER;
  const yours = useMemo(() => [...byId.values()].filter((m) => m.role === MessageRole.USER).map((m) => m.text), [byId]);
  return (
    <section className="run" id={runAnchor(run.id)} data-focused={focused || undefined} aria-label={label} tabIndex={-1}>
      <div className="run-head">
        <div className="run-line">
          <span className="light-slot">
            <LightShape state={runLight(run)} />
          </span>
          <span className="run-trigger">{trigger}</span>
          <span className="num">{when}</span>
          {inferred ? (
            // Honest, and quiet: a word beside the time, not a chip of its own (DESIGN 8.3).
            <span className="run-inferred" title="The agent sent no report, so Semper inferred this run from its messages.">
              inferred
              <span className="sr-only">. The agent sent no report, so Semper inferred this run from its messages.</span>
            </span>
          ) : null}
          <span className="run-rule" aria-hidden="true" />
          <span className="run-state" data-tone={tone(run)}>
            {stateWords}
          </span>
          {took ? <span className="num">{took}</span> : null}
          {handable ? <SendToButton source={source} className="text-action run-send" /> : null}
        </div>
        {talk || (script && run.summary === "Started.") ? null : reported && !local && run.summary ? (
          // Every row of an agent that reports to Semper is its own word (DECISIONS 175).
          <p className="run-summary">
            <span {...citeAttrs({ id: `r:${run.id}`, key: boxKey || botKey, runId: run.id })}>{run.summary} </span>
            <span className="tag" title={ownWord}>
              reported
            </span>
            <span className="sr-only">{ownWord}</span>
          </p>
        ) : !inferred && run.summary ? (
          <p className="run-summary" {...citeAttrs({ id: `r:${run.id}`, key: boxKey || botKey, runId: run.id })}>
            {run.summary}
          </p>
        ) : null}
        <SentToLine list={handed?.get(sourceKey("run"))} lead="Sent its report to" />
      </div>
      <RunWorkLine work={work} />
      {retryRead ? <ThreadReadError message="Semper could not load these messages." retry={retryRead} /> : null}
      {!flow && !retryRead ? <p className="msg-time">Reading the messages.</p> : null}
      {flow?.map((m) => (
        <MessageView
          key={m.entryId}
          m={m}
          showVia={vias.has(m.entryId)}
          showAuthor={authors.has(m.entryId)}
          item={item}
          botKey={botKey}
          botName={botName}
          interrupts={interrupts}
          provider={provider}
          cards={cardUrls}
          reported={reported}
          appBotId={appBotId}
          ownWord={talk && !own && !local ? ownWord : undefined}
          prose={local && !script}
          yours={yours}
        />
      ))}
      <RunFooter run={run} artifacts={artifacts} reported={fromReport} question={question} botName={botName} />
      {outputsSent.map(([k, list]) => (
        <SentToLine key={k} list={list} lead={`Sent ${outputTitle(run, k.slice("output:".length))} to`} />
      ))}
      {run.closedAt && handable ? <SendBack run={run} messages={messages} source={source} sent={handed?.get(sourceKey("run"))} answers={answers} /> : null}
      {run.closedAt ? <RateRun run={run} /> : null}
    </section>
  );
}

/** What an output a run made is called, for "Sent Fix the cache to triage". */
function outputTitle(run: Run, url: string): string {
  const a = runCards(run).cards.find((c) => c.url === url);
  return a?.title.trim() || "a link";
}

function itemDate(it: ThreadItem): Date | undefined {
  return it.kind === "run" ? toDate(it.run.openedAt) : it.dueAt;
}

/** The whole wait, for screen readers: they hear it once, not every second. */
function holdSeconds(p: PendingSend): number {
  return p.sendAt ? Math.round((p.sendAt.getTime() - p.at.getTime()) / 1000) : 0;
}

interface BubbleProps {
  p: PendingSend;
  botName: string;
  onRetry: () => void;
  onDiscard: () => void;
  onUndo: () => void;
  onSendNow: () => void;
}

/**
 * The end of the thread: the agent's next scheduled run, from its routines
 * (DECISIONS 216). Nothing when none is on or none says when, nor while its
 * platform is not connected: what Semper last read may be long over.
 */
export function NextRun({ bot, now, job }: { bot: Bot; now: Date; /** Only this job's, in its own thread (DECISIONS 334); "" for a chat, which has none. */ job?: string }) {
  const routines = job === undefined ? bot.routines : bot.routines.filter((r) => r.name.trim().toLowerCase() === job.trim().toLowerCase());
  const words = bot.gone || isAway(bot) ? "" : nextRunWords(routines, now);
  return words ? <p className="thread-next">{words}</p> : null;
}

/** How long a found message stays marked. */
const FOUND_MS = 2_000;

/**
 * Shows a search hit (DECISIONS 214): the message, or the run's report when
 * the hit has no entry. A note the run's work line holds opens it first.
 */
function showFound(entryId: string, runId: string): void {
  const target = (entryId && (document.getElementById(messageAnchor(entryId)) ?? document.getElementById(askAnchor(entryId)))) || document.getElementById(runAnchor(runId));
  if (!target) return;
  for (let d = target.closest("details"); d; d = d.parentElement?.closest("details") ?? null) d.open = true;
  const shown = target.classList.contains("run-step-anchor") ? (target.closest(".run-step") ?? target) : target;
  shown.scrollIntoView?.({ block: entryId ? "center" : "start" });
  shown.setAttribute("data-found", "");
  setTimeout(() => shown.removeAttribute("data-found"), FOUND_MS);
}

/**
 * The end of the thread while the agent runs a turn: its working light, and
 * how long since it last said or did something Semper saw. The provider's
 * own working state (Bot.running, health working) drives it, so it shows
 * before the agent writes anything and goes as soon as the turn ends.
 */
function WorkingRow({ bot, now, last }: { bot: Bot; now: Date; last: Date | undefined }) {
  return (
    <div className="msg-working" role="status" aria-label={`${bot.name} is working`}>
      <span className="light-slot">
        <LightShape state="working" />
      </span>
      <span className="msg-working-text">{bot.name} is working</span>
      {last ? <span className="msg-working-when">last update {ago(last, now)}</span> : null}
    </div>
  );
}

export function PendingBubble({ p, botName, onRetry, onDiscard, onUndo, onSendNow }: BubbleProps) {
  const holding = p.phase === "holding";
  const now = useCountdownClock(holding);
  return (
    <div className="msg msg-user" data-phase={p.phase}>
      {/* A quoted reply shows its quote in the bubble; only a linked one needs the line. */}
      <HandedOverLine from={handedFrom(p.citations)} />
      <ReplyLine entryId={p.replyToEntryId ?? ""} botName={botName} />
      <MessageFiles files={p.attachments ?? []} />
      {p.text || !p.attachments?.length ? (
        <div className="bubble">
          <UserText text={p.text} />
        </div>
      ) : null}
      {holding ? (
        <div className="msg-meta">
          {/* The countdown ticks for the eye; screen readers hear it once. */}
          <span aria-hidden="true">{sendWords(p, now)}</span>
          <span className="sr-only" role="status">
            Sending in {holdSeconds(p)} seconds. Undo takes it back{p.batch ? " from every agent it goes to" : ""}.
          </span>
          <button type="button" className="button" onClick={onUndo}>
            Undo
          </button>
          <button type="button" className="button button-quiet" onClick={onSendNow}>
            Send now
          </button>
        </div>
      ) : (
        <div className="msg-meta" role={p.phase === "failed" || p.phase === "unknown" ? "alert" : "status"}>
          <span>{sendWords(p)}</span>
          {p.phase === "failed" ? (
            <button type="button" className="button" onClick={onRetry}>
              Retry
            </button>
          ) : null}
          {p.phase === "failed" || p.phase === "unknown" ? (
            <button type="button" className="button button-quiet" onClick={onDiscard}>
              Discard
            </button>
          ) : null}
        </div>
      )}
    </div>
  );
}

interface Props {
  bot: Bot;
  duties: readonly Duty[];
  interrupts: readonly Interrupt[];
  now: Date;
  /** Opens the thread at this run (the /run deep link, or a search hit). */
  focusRunId?: string;
  /** Shows this message of focusRunId: a search hit (DECISIONS 214). Empty for the run itself. */
  focusEntryId?: string;
  /** Changes with each jump, so the same hit can be shown again. */
  focusNonce?: number;
  pending: readonly PendingSend[];
  onRetry: (key: string) => void;
  onDiscard: (key: string) => void;
  onLanded: (keys: readonly string[]) => void;
  onUndo: (key: string) => void;
  onSendNow: (key: string) => void;
  /** The agent can get a message here, so each message offers Reply (DECISIONS 193). */
  canReply?: boolean;
  /** Shown at the thread's end, after what is on its way: the agent's Suggested section (DECISIONS 260). */
  tail?: ReactNode;
  /** The runs are the person's own command, which reports and reads nothing (DECISIONS 353). */
  script?: boolean;
  /** One of the agent's chats (DECISIONS 334): its runs alone. Unset for an agent with one thread. */
  chat?: ChatPlace;
}

/** What a thread shows when it is one of an agent's chats, or "" for its runs in none. */
export interface ChatPlace {
  id: string;
  /** The job every run here is of, by name; "" for a conversation. */
  job: string;
  /** The box under it (lib/chats.ts boxKeyOf). */
  boxKey: string;
  /** Its newest run is at work, and when it last said something. */
  working: boolean;
  last?: Date;
  /** The line at its start: whose account it is, or what is here. */
  start: string;
}

/**
 * One agent's conversation, oldest at the top, the view starting at the
 * bottom. Each run opens with a divider: who started it, when, its light and
 * its report. Older runs load as you scroll up.
 */
export function Thread({
  bot,
  duties,
  interrupts,
  now,
  focusRunId,
  focusEntryId,
  focusNonce,
  pending,
  onRetry,
  onDiscard,
  onLanded,
  onUndo,
  onSendNow,
  canReply = false,
  tail,
  chat,
  script,
}: Props) {
  const runs = useThreadRuns(bot.botKey, chat?.id);
  const boxKey = chat?.boxKey ?? bot.botKey;
  const list = useMemo(() => runs.data?.pages.flatMap((p) => p.runs) ?? [], [runs.data]);
  const ids = useMemo(() => list.map((r) => r.id), [list]);
  const reads = useRunReads(ids);
  const { messages, retries } = useMemo(() => {
    const messages = new Map<string, Message[]>();
    const retries = new Map<string, () => void>();
    ids.forEach((id, i) => {
      const read = reads[i];
      if (read?.data) messages.set(id, read.data.messages);
      if (read?.retry) retries.set(id, read.retry);
    });
    return { messages, retries };
  }, [ids, reads]);
  const items = useMemo(() => buildThread(list, messages, duties, { complete: !runs.hasNextPage }), [list, messages, duties, runs.hasNextPage]);

  // A send stays on screen until its message shows up in the thread.
  const all = useMemo(() => [...messages.values()].flat(), [messages]);
  const handed = useMemo(() => {
    const m = new Map<string, Map<string, HandedOff[]>>();
    ids.forEach((id, i) => {
      const list = reads[i]?.data?.handedOff;
      if (list && list.length > 0) m.set(id, handedOffBy(list));
    });
    return m;
  }, [ids, reads]);
  const replying = useMemo<Replying>(
    () => ({ canReply, byId: new Map(all.filter((m) => m.entryId).map((m) => [m.entryId, m])), handed, boxKey }),
    [canReply, all, handed, boxKey],
  );
  const landed = pending.filter((p) => hasLanded(p, all)).map((p) => p.key);
  const landedKey = landed.join(",");
  useEffect(() => {
    if (landedKey) onLanded(landedKey.split(","));
  }, [landedKey, onLanded]);
  const shown = pending.filter((p) => !landed.includes(p.key));

  const questions = useMemo(() => {
    const m = new Map<string, Interrupt>();
    for (const i of interrupts) {
      if (i.kind === InterruptKind.QUESTION && i.runId && (i.state === InterruptState.OPEN || i.state === InterruptState.RESOLVING)) m.set(i.runId, i);
    }
    return m;
  }, [interrupts]);

  // Older runs: load when the top comes near, or on the button.
  const scroller = useRef<HTMLDivElement>(null);
  const sentinel = useRef<HTMLDivElement>(null);
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = runs;
  // After a failed page, both automatic paths wait for an explicit retry.
  const canPage = hasNextPage && !runs.isFetching && !runs.isError;
  useEffect(() => {
    const el = sentinel.current;
    if (!el || !canPage || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) void fetchNextPage();
      },
      { root: scroller.current, rootMargin: "400px 0px 0px 0px" },
    );
    io.observe(el);
    return () => io.disconnect();
  }, [canPage, fetchNextPage]);

  // The deep link: page back until the run is loaded, then show it once.
  const shownFocus = useRef<string | undefined>(undefined);
  const focusItem = focusRunId ? items.find((i): i is RunItem => i.kind === "run" && i.run.id === focusRunId) : undefined;
  useEffect(() => {
    if (!focusRunId || focusItem) return;
    if (canPage) void fetchNextPage();
    else if (runs.isFetchNextPageError) sentinel.current?.scrollIntoView?.({ block: "start" });
  }, [focusRunId, focusItem, canPage, runs.isFetchNextPageError, fetchNextPage]);
  const focusKey = focusRunId ? `${focusRunId}|${focusEntryId ?? ""}|${focusNonce ?? 0}` : undefined;
  useEffect(() => {
    if (!focusRunId || !focusKey || !focusItem || focusItem.messages === undefined || shownFocus.current === focusKey) return;
    shownFocus.current = focusKey;
    if (focusEntryId !== undefined) {
      showFound(focusEntryId, focusRunId);
      return;
    }
    const target =
      (focusItem.askEntryId && document.getElementById(askAnchor(focusItem.askEntryId))) || document.getElementById(runAnchor(focusRunId));
    target?.scrollIntoView?.({ block: focusItem.askEntryId ? "center" : "start" });
  }, [focusRunId, focusEntryId, focusKey, focusItem]);

  // A citation's chip asked to show words that were not loaded yet: mark them once they are.
  useEffect(() => flushMark());

  if (runs.isPending) return <p className="state-line thread">Reading the thread.</p>;
  if (!runs.data) {
    return (
      <div className="state-line thread">
        <ThreadReadError message="Semper could not load this thread." retry={runs.refetch} />
      </div>
    );
  }

  const empty = items.length === 0 && shown.length === 0;
  return (
    <ReplyingContext.Provider value={replying}>
    <div className="thread" id={SCROLLER_ID} ref={scroller}>
      <div className="thread-inner column">
        <div ref={sentinel} aria-hidden="true" />
        {runs.isFetchNextPageError ? (
          <ThreadReadError message="Semper could not load older runs." retry={fetchNextPage} />
        ) : runs.isRefetchError ? (
          <ThreadReadError message="Semper could not refresh this thread." retry={runs.refetch} />
        ) : hasNextPage ? (
          <div className="thread-older">
            <button type="button" className="button button-quiet" disabled={isFetchingNextPage} onClick={() => void fetchNextPage()}>
              {isFetchingNextPage ? "Loading older runs" : "Load older runs"}
            </button>
          </div>
        ) : items.length > 0 ? (
          <p className="thread-start">{chat?.start || `The start of what Semper has from ${bot.name}.`}</p>
        ) : null}

        {empty && bot.provider === SEMPER_PROVIDER && !bot.gone && !chat ? (
          <NewOwnBot botKey={bot.botKey} name={bot.name} />
        ) : empty ? (
          <div className="thread-empty">
            <h2>No runs yet</h2>
            <p>
              {bot.gone
                ? bot.provider === SEMPER_PROVIDER
                  ? "You archived it before its first run."
                  : "Nothing reached Semper before it was removed."
                : chat
                  ? "What happens in this chat shows up here."
                : bot.provider === "claude-desktop"
                  ? "Its runs show up here once Claude Desktop starts it."
                  : `Send ${bot.name} a message to start one. Its scheduled runs show up here too.`}
            </p>
          </div>
        ) : null}

        {items.map((it, i) => {
          const at = itemDate(it);
          const prev = i > 0 ? itemDate(items[i - 1]!) : undefined;
          const day =
            at && (!prev || !sameDay(prev, at)) ? (
              <p key={`day:${at.toDateString()}`} className="day">
                <span>{dayWords(at, now)}</span>
              </p>
            ) : null;
          const body = it.kind === "run" ? (
            <RunBlock
              key={it.key}
              item={it}
              retryRead={retries.get(it.run.id)}
              now={now}
              focused={it.run.id === focusRunId}
              question={questions.get(it.run.id)}
              botKey={bot.botKey}
              botName={bot.name}
              interrupts={interrupts}
              provider={providerName(bot.provider)}
              reported={isReported(bot.provider)}
              script={script}
              appBotId={bot.appBotId}
            />
          ) : (
            <p key={it.key} className="missed">
              <span className="light-slot">
                <LightShape state="missed" />
              </span>
              <span>
                Missed a deadline: {it.duty.name}, due {dayClock(it.dueAt, now)}
              </span>
              <span className="run-rule" aria-hidden="true" />
            </p>
          );
          return day ? [day, body] : body;
        })}

        {shown.length > 0 ? (
          <div className="run">
            {shown.map((p) => (
              <PendingBubble
                key={p.key}
                p={p}
                botName={bot.name}
                onRetry={() => onRetry(p.key)}
                onDiscard={() => onDiscard(p.key)}
                onUndo={() => {
                  onUndo(p.key);
                  document.getElementById(COMPOSER_ID)?.focus();
                }}
                onSendNow={() => onSendNow(p.key)}
              />
            ))}
          </div>
        ) : null}

        {(chat ? chat.working : bot.running || bot.health === BotHealth.WORKING) ? <WorkingRow bot={bot} now={now} last={chat ? chat.last : toDate(bot.lastActivityAt)} /> : null}
        <NextRun bot={bot} now={now} job={chat?.job} />
        {tail}
      </div>
    </div>
    </ReplyingContext.Provider>
  );
}
