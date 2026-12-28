import { useCallback, useEffect, useMemo, useState, type ComponentProps } from "react";
import { Link, Navigate, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { AskAction, BotHealth, ChatKind, RunState, type Bot, type Chat, type Interrupt, type Run, type ThreadHit } from "../gen/semper/v1/semper_pb";
import { useAnswers } from "../lib/answers";
import { isReported } from "../lib/official";
import type { OneOptions } from "../lib/sends";
import { About } from "../components/About";
import { AskDock } from "../components/AskCard";
import { ChatList, stillSending } from "../components/ChatList";
import { Composer } from "../components/Composer";
import { CiteLayer } from "../components/Cite";
import { LightShape } from "../components/Light";
import { OpenInApp } from "../components/OpenInApp";
import { SearchGlyph } from "../components/Icons";
import { ThreadSearch } from "../components/ThreadSearch";
import { COMPOSER_ID, PendingBubble, Thread, scrollThreadToEnd, type ChatPlace } from "../components/Thread";
import { TopbarStar } from "../components/FavoriteStar";
import { Topbar } from "../components/Topbar";
import { AwayNote } from "../components/Away";
import { StopButton } from "../components/Verbs";
import { TopbarKeepGoing } from "../components/KeepGoing";
import { isStuck, keepGoingOf } from "../lib/keepGoing";
import { useBoxCommands } from "../components/ThreadCommands";
import { agentLight, agentStateWords, isAway } from "../lib/agents";
import { SEMPER_PROVIDER } from "../lib/bots";
import { LOCAL_PROVIDER, onlyReports } from "../lib/ownBots";
import { useChat, useRun, useSnapshot } from "../lib/data";
import { OTHER, boxKeyOf, cannotWrite, chatItem, chatTitle, chatsOf, hasChats, nameOfChat, oneThread, ownAccount } from "../lib/chats";
import { waiting } from "../lib/interrupts";
import { useViewing } from "../lib/live";
import { clearNewDeadline, useNewDeadlineRequest } from "../lib/jump";
import { useNow } from "../lib/now";
import { allRuns } from "../lib/runs";
import { useNotesFor } from "../lib/pinned";
import { useFollowNewChat } from "../lib/followChat";
import { useSends } from "../lib/sends";
import { providerName, toDate } from "../lib/proto";
import { agentNow } from "../lib/sidebar";
import { membersOf } from "../lib/members";
import { AgentMark } from "../components/AgentMark";
import { ArchivedBot } from "../components/SemperBots";
import { Suggested } from "../components/Suggested";
import { LoadError, Loading } from "./Loading";

/** /agent/$botKey */
export function AgentRoute() {
  const { botKey } = useParams({ from: "/agent/$botKey" });
  return <AgentScreen botKey={botKey} />;
}

/** /agent/$botKey/chat/$chatId: one of its chats (DECISIONS 334), at a run of it when the address names one. */
export function ChatRoute() {
  const { botKey, chatId } = useParams({ from: "/agent/$botKey/chat/$chatId" });
  const { run, entry } = useSearch({ from: "/agent/$botKey/chat/$chatId" });
  const snap = useSnapshot();
  // A script that does one thing has one thread, and it is the bot's page.
  const one = oneThread(snap.data?.bots.find((b) => b.botKey === botKey), chatsOf(snap.data, botKey));
  return <AgentScreen botKey={botKey} chatId={one ? undefined : chatId} focusRunId={run} focusEntryId={entry} />;
}

/**
 * /agent/$botKey/other: what it did without saying in which chat. Words you
 * sent wait here too; once a chat takes them, the page follows them there.
 */
export function OtherRoute() {
  const { botKey } = useParams({ from: "/agent/$botKey/other" });
  const { run, entry } = useSearch({ from: "/agent/$botKey/other" });
  const at = useRun(run);
  const chatId = at.data?.run?.chatId;
  if (run && chatId) return <Navigate to="/agent/$botKey/chat/$chatId" params={{ botKey, chatId }} search={{ run, ...(entry ? { entry } : {}) }} replace />;
  return <AgentScreen botKey={botKey} chatId="" focusRunId={run} focusEntryId={entry} />;
}

/**
 * The open question a reply answers, for an agent that reports to Semper: its
 * answer goes back as words (AnswerAsk CUSTOM), so the question closes. A
 * reply with notes, files or quotes stays a message.
 */
export function reportedAsk(provider: string, interrupts: readonly Interrupt[], replyTo: string | undefined, opts?: OneOptions): Interrupt | undefined {
  if (!replyTo || !isReported(provider) || (opts?.noteIds?.length ?? 0) > 0 || (opts?.attachments?.length ?? 0) > 0 || (opts?.citations?.length ?? 0) > 0) return undefined;
  return interrupts.find((i) => i.ask?.entryId === replyTo && i.ask.actions.includes(AskAction.CUSTOM));
}

/** ⌘F, or Ctrl+F: search this thread (DECISIONS 214). */
export function isFindKey(e: KeyboardEvent): boolean {
  return (e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "f";
}

/** A search hit to show in the thread; n changes with each jump, so the same one can be shown again. */
interface Jump {
  runId: string;
  entryId: string;
  n: number;
}

const NO_DUTIES: never[] = [];

/** One of an agent's chats as its thread shows it, or "" for its runs in none. */
function chatPlace(bot: Bot, chatId: string, chat: Chat | undefined, last: Run | undefined): ChatPlace {
  const job = chat?.kind === ChatKind.JOB ? chatTitle(chat) : "";
  return {
    id: chatId,
    job,
    boxKey: boxKeyOf(bot.botKey, chatId),
    working: !isAway(bot) && last?.state === RunState.RUNNING,
    last: toDate(last?.lastActivityAt),
    start: `${job ? "The start of this job" : chat ? "The start of this chat" : "The start"} in Semper. ${ownAccount(bot)}`.trim(),
  };
}

/** The thread's box with its "@" and "/" (DECISIONS 211): this agent's Stop and routines, as the top bar and Details have them. */
function AgentComposer({ bot, last, ...props }: Omit<ComponentProps<typeof Composer>, "commands"> & { bot: Bot; last: Run | undefined }) {
  const commands = useBoxCommands(bot, last);
  return <Composer {...props} commands={commands} />;
}

function tone(health: BotHealth): "needs" | "alert" | undefined {
  if (health === BotHealth.NEEDS_YOU) return "needs";
  if (health === BotHealth.MISSED || health === BotHealth.DEGRADED) return "alert";
  return undefined;
}

interface ScreenProps {
  botKey: string;
  /** One of its chats, "" for its runs in none (DECISIONS 334). Unset: the agent's own page. */
  chatId?: string;
  /** Opens the thread at this run, and at this message of it. */
  focusRunId?: string;
  focusEntryId?: string;
}

/**
 * One agent: its header, its thread, the composer. An agent with chats has a
 * page that lists them (DECISIONS 334), and this screen for each: the same
 * header and box, the runs and the asks of that chat alone.
 */
export function AgentScreen({ botKey, chatId, focusRunId, focusEntryId }: ScreenProps) {
  const snap = useSnapshot();
  const now = useNow();
  const navigate = useNavigate();
  const many = hasChats(snap.data, botKey);
  // The agent's page, as a list of its chats: words written there are for no chat in particular.
  const page = many && chatId === undefined;
  const sends = useSends(botKey, page ? "" : chatId);
  const { chat, missing } = useChat(botKey, chatId || undefined);
  const answers = useAnswers();
  const notesFor = useNotesFor();
  const [aboutOpen, setAboutOpen] = useState(false);
  // New deadline from ⌘K: open Details with the add form (DESIGN 7.7).
  const deadlineRequest = useNewDeadlineRequest(botKey);
  const [addDeadline, setAddDeadline] = useState(0);
  useEffect(() => {
    if (deadlineRequest === 0) return;
    setAboutOpen(true);
    setAddDeadline(deadlineRequest);
    clearNewDeadline();
  }, [deadlineRequest]);
  // Keep going from the top bar: open Details at its turn-on step.
  const [keepGoingAsk, setKeepGoingAsk] = useState(0);
  useViewing(botKey);

  // Search in this thread (DECISIONS 214): ⌘F, or the top bar's search. It
  // takes the side panel's place: Details or search, one at a time.
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchFocus, setSearchFocus] = useState(0);
  const [query, setQuery] = useState("");
  const [jump, setJump] = useState<Jump | undefined>(undefined);
  const openSearch = () => {
    setSearchOpen(true);
    setAboutOpen(false);
    setSearchFocus((n) => n + 1);
  };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!isFindKey(e) || document.querySelector("[role=dialog]")) return;
      e.preventDefault();
      openSearch();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  useEffect(() => {
    setSearchOpen(false);
    setQuery("");
    setJump(undefined);
  }, [botKey, chatId]);
  const onJump = (hit: ThreadHit) => {
    if (many && hit.chatId !== chatId) {
      // In another of its chats: that one opens, at the message.
      const search = { run: hit.runId, ...(hit.entryId ? { entry: hit.entryId } : {}) };
      if (hit.chatId) void navigate({ to: "/agent/$botKey/chat/$chatId", params: { botKey, chatId: hit.chatId }, search });
      else void navigate({ to: "/agent/$botKey/other", params: { botKey }, search });
      return;
    }
    setJump((j) => ({ runId: hit.runId, entryId: hit.entryId, n: (j?.n ?? 0) + 1 }));
  };

  // On the agent's page a send shows until its run does.
  const { landed, pending } = sends;
  const taken = page ? pending.filter((p) => !stillSending(p)).map((p) => p.key).join(",") : "";
  useEffect(() => {
    if (taken) landed(taken.split(","));
  }, [taken, landed]);

  const openChat = useCallback((id: string) => void navigate({ to: "/agent/$botKey/chat/$chatId", params: { botKey, chatId: id } }), [navigate, botKey]);
  const chats = useMemo(() => chatsOf(snap.data, botKey), [snap.data, botKey]);
  // A bot that answers at once opens its new chat there: Semper's own, and the person's own while it listens (DECISIONS 353).
  const here = snap.data?.bots.find((b) => b.botKey === botKey);
  const ownPage = chatId === undefined && (here?.provider === SEMPER_PROVIDER || here?.route === "listening");
  useFollowNewChat(ownPage && !aboutOpen && !searchOpen, ownPage && pending.length > 0, chats, openChat);

  if (snap.isPending) return <Loading />;
  if (snap.isError || !snap.data) return <LoadError error={snap.error} />;
  const bot = snap.data.bots.find((b) => b.botKey === botKey);
  if (!bot) {
    return (
      <>
        <Topbar>
          <div className="topbar-name">
            <h1>Unknown agent</h1>
          </div>
        </Topbar>
        <div className="state-line">
          <p>Semper does not know this agent.</p>
          <p>
            <Link to="/">Go to the Inbox</Link>
          </p>
        </div>
      </>
    );
  }
  if (chatId && !chat) {
    if (!missing) return <Loading />;
    return (
      <>
        <Topbar>
          <div className="topbar-name">
            <h1>Unknown chat</h1>
          </div>
        </Topbar>
        <div className="state-line">
          <p>Semper does not know this chat of {bot.name}.</p>
          <p>
            <Link to="/agent/$botKey" params={{ botKey }}>
              Go to its chats
            </Link>
          </p>
        </div>
      </>
    );
  }
  const runs = allRuns(snap.data).filter((r) => r.botKey === botKey);
  // In a chat, its own newest run: what Stop and the box are about.
  const last = chatId === undefined ? runs[0] : (chat?.lastRun ?? runs.find((r) => r.chatId === chatId));
  const duties = snap.data.duties.filter((d) => d.botKey === botKey);
  // Not connected: what it asked before cannot be answered from here (DECISIONS 321).
  const away = isAway(bot);
  const interrupts = away ? [] : snap.data.interrupts.filter((i) => i.botKey === botKey && (chatId === undefined || i.chatId === chatId));
  const item = chat ? chatItem(chat, waiting(snap.data), away) : undefined;
  const place = chatId === undefined ? undefined : chatPlace(bot, chatId, chat, last);
  const boxKey = boxKeyOf(botKey, chatId);
  // A script of the person's own (DECISIONS 353): it reports and asks, and reads nothing else.
  const script = onlyReports(bot, chats);
  // Keep going saw no progress after its nudge: a stuck light (DESIGN 7.16),
  // unless something needs the person, which says more.
  const stuck = !away && isStuck(keepGoingOf(snap.data, botKey)) && bot.health !== BotHealth.NEEDS_YOU;

  return (
    <>
      <Topbar
        actions={
          <>
            {place ? null : <TopbarStar target={{ botKey: bot.botKey }} name={bot.name} />}
            {place && !place.working ? null : <StopButton bot={bot} run={last} />}
            {away || place || script ? null : (
              <TopbarKeepGoing
                bot={bot}
                onAsk={() => {
                  setAboutOpen(true);
                  setSearchOpen(false);
                  setKeepGoingAsk((n) => n + 1);
                }}
              />
            )}
            <OpenInApp botKey={bot.botKey} botName={bot.name} appBotId={bot.appBotId} className="button button-quiet topbar-open" />
            <button
              type="button"
              className="icon-button topbar-search"
              aria-label="Search this thread (⌘F)"
              title="Search this thread (⌘F)"
              aria-expanded={searchOpen}
              onClick={() => (searchOpen ? setSearchOpen(false) : openSearch())}
            >
              <SearchGlyph />
            </button>
            <button
              type="button"
              className="button button-quiet"
              aria-expanded={aboutOpen}
              onClick={() => {
                setAboutOpen((o) => !o);
                setSearchOpen(false);
                setKeepGoingAsk(0);
              }}
            >
              Details
            </button>
          </>
        }
      >
        {place ? (
          <>
            <div className="topbar-name page-crumbs">
              <span className="light-slot">
                <LightShape state={item?.light ?? (place.working ? "working" : "quiet")} />
              </span>
              <AgentMark bot={bot} members={membersOf(bot, snap.data.bots)} />
              <Link className="page-crumb" to="/agent/$botKey" params={{ botKey }}>
                {bot.name}
              </Link>
              <span className="page-crumb-sep" aria-hidden="true">
                /
              </span>
              <h1>{chat ? chatTitle(chat) : OTHER}</h1>
              {item && item.light !== "ran" && item.light !== "quiet" ? (
                <span className="topbar-state" data-tone={item.light === "needs" ? "needs" : item.light === "failed" ? "alert" : undefined}>
                  {item.lightWords}
                </span>
              ) : null}
            </div>
            <p className="topbar-now">{item?.line ?? (chat ? "" : `What ${bot.name} did without saying in which chat.`)}</p>
          </>
        ) : (
          <>
            <div className="topbar-name">
              <span className="light-slot">
                <LightShape state={stuck ? "missed" : agentLight(bot, last)} />
              </span>
              <AgentMark bot={bot} members={membersOf(bot, snap.data.bots)} />
              <h1>{bot.name}</h1>
              <span className="topbar-state" data-tone={stuck ? "alert" : tone(bot.health)}>
                {stuck ? "Stuck: no progress after a nudge" : agentStateWords(bot, last)}
              </span>
            </div>
            <p className="topbar-now">{agentNow(bot, snap.data, now)}</p>
          </>
        )}
      </Topbar>
      <div className="thread-wrap">
        <div className="thread-col">
          {page ? (
            <ChatList
              bot={bot}
              snap={snap.data}
              now={now}
              sending={pending.filter(stillSending).map((p) => (
                <PendingBubble
                  key={p.key}
                  p={p}
                  botName={bot.name}
                  onRetry={() => sends.retry(p.key)}
                  onDiscard={() => sends.discard(p.key)}
                  onUndo={() => {
                    sends.undo(p.key);
                    document.getElementById(COMPOSER_ID)?.focus();
                  }}
                  onSendNow={() => sends.sendNow(p.key)}
                />
              ))}
            >
              <Suggested botKeys={[botKey]} />
            </ChatList>
          ) : (
            <Thread
              key={boxKeyOf(botKey, chatId)}
              bot={bot}
              duties={place ? NO_DUTIES : duties}
              interrupts={interrupts}
              now={now}
              focusRunId={jump?.runId ?? focusRunId}
              focusEntryId={jump ? jump.entryId : focusEntryId}
              focusNonce={jump?.n}
              pending={pending}
              onRetry={sends.retry}
              onDiscard={sends.discard}
              onLanded={sends.landed}
              onUndo={sends.undo}
              onSendNow={sends.sendNow}
              canReply={!bot.gone && !away && bot.provider !== "claude-desktop" && (!chat || chat.writable)}
              tail={place ? undefined : <Suggested botKeys={[botKey]} />}
              chat={place}
              script={script || (bot.provider === LOCAL_PROVIDER && chat !== undefined && !chat.writable)}
            />
          )}
          <div className="composer-wrap">
            <div className="column">
              {bot.gone && bot.provider === SEMPER_PROVIDER ? (
                <ArchivedBot bot={bot} />
              ) : bot.gone ? (
                <p className="composer-hint">{bot.isGroup ? "This group chat" : "This agent"} was removed from {providerName(bot.provider)}, so it cannot get messages.</p>
              ) : away ? (
                <AwayNote bot={bot} providers={snap.data.providers} now={now} />
              ) : bot.provider === "claude-desktop" ? (
                <p className="composer-hint">
                  Claude Desktop starts this task on its own, while the app is open. Semper cannot start it or write to it. To run it now, open Claude
                  Desktop, then Code, then Scheduled.
                </p>
              ) : script ? (
                <>
                  {page ? null : <AskDock interrupts={interrupts} botKey={botKey} botName={bot.name} provider={providerName(bot.provider)} />}
                  <p className="composer-hint">{bot.name} reports to you and can ask you something. It does not read messages, so there is no box here.</p>
                </>
              ) : chat && !chat.writable ? (
                <>
                  <AskDock interrupts={interrupts} botKey={botKey} botName={bot.name} provider={providerName(bot.provider)} />
                  <p className="composer-hint">
                    {cannotWrite(chat, bot)} To give {bot.name} work,{" "}
                    <Link to="/agent/$botKey" params={{ botKey }}>
                      write on its page
                    </Link>
                    .
                  </p>
                </>
              ) : (
                <>
                  {/* On the agent's page each ask is in its chat: the row says so and opens it. */}
                  {page ? null : <AskDock interrupts={interrupts} botKey={botKey} botName={bot.name} provider={providerName(bot.provider)} />}
                  <AgentComposer
                  key={boxKey}
                  bot={bot}
                  last={last}
                  botKey={botKey}
                  boxKey={boxKey}
                  place={page || chatId === "" ? "page" : place ? "chat" : undefined}
                  botName={bot.name}
                  notes={notesFor(botKey)}
                  route={isReported(bot.provider) ? bot.route : undefined}
                  onSend={(text, opts, replyToEntryId) => {
                    // An agent that reports to Semper takes a reply to its question as the answer (DECISIONS 175).
                    const asked = reportedAsk(bot.provider, interrupts, replyToEntryId ?? opts?.replyTo?.entryId, opts);
                    const words = opts?.draftText ?? text;
                    if (asked) answers.answer(asked, { action: AskAction.CUSTOM, values: [], label: words, text: words });
                    else sends.send(text, replyToEntryId, opts);
                    scrollThreadToEnd();
                  }}
                  onUndo={sends.undoLatest}
                  />
                </>
              )}
            </div>
          </div>
        </div>
        {searchOpen ? (
          <ThreadSearch
            botKey={botKey}
            botName={bot.name}
            now={now}
            query={query}
            onQuery={setQuery}
            focusRequest={searchFocus}
            onJump={onJump}
            onClose={() => setSearchOpen(false)}
            chatName={many ? (id) => nameOfChat(snap.data, botKey, id) : undefined}
          />
        ) : null}
        {aboutOpen ? <About bot={bot} duties={duties} runs={runs} now={now} addDeadline={addDeadline} keepGoing={keepGoingAsk} onClose={() => setAboutOpen(false)} /> : null}
      </div>
      {/* Words selected in its messages can be cited into the composer (DECISIONS 155); not where it cannot get messages. */}
      {bot.gone || away || bot.provider === "claude-desktop" ? null : <CiteLayer onSaved={() => document.getElementById(COMPOSER_ID)?.focus()} />}
    </>
  );
}
