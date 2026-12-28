import { useMemo, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { ChatKind, RunState, type Bot, type GetSnapshotResponse, type Run } from "../gen/semper/v1/semper_pb";
import { SEMPER_PROVIDER } from "../lib/bots";
import { LOCAL_PROVIDER } from "../lib/ownBots";
import { OTHER, chatItems, chatRuns, chatsOf, looseAsks, ownAccount, type ChatItem } from "../lib/chats";
import { useAgentChats } from "../lib/data";
import { askPreview, rowLight } from "../lib/interrupts";
import type { PendingSend } from "../lib/pending";
import { toDate } from "../lib/proto";
import { isOpen } from "../lib/runs";
import { shortWhen } from "../lib/time";
import { LightShape } from "./Light";
import { NextRun } from "./Thread";

function Row({ c, now }: { c: ChatItem; now: Date }) {
  const runs = chatRuns(c.chat);
  return (
    <li>
      <Link to="/agent/$botKey/chat/$chatId" params={{ botKey: c.chat.botKey, chatId: c.chat.id }} className="chat-row" data-needs={c.needs > 0 || undefined}>
        <span className="light-slot">
          <LightShape state={c.light} />
        </span>
        <span className="chat-title">
          {c.title}
          <span className="sr-only">, {c.lightWords}</span>
        </span>
        <span className="chat-when num">
          {runs ? `${runs}, ` : ""}
          {c.when ? shortWhen(c.when, now) : ""}
        </span>
        {c.line ? <span className="chat-line">{c.line}</span> : null}
      </Link>
    </li>
  );
}

function Section({ id, label, items, now }: { id: string; label?: string; items: readonly ChatItem[]; now: Date }) {
  if (items.length === 0) return null;
  return (
    <section aria-labelledby={label ? id : undefined} aria-label={label ? undefined : "Chats"}>
      {label ? (
        <h2 className="chat-list-label" id={id}>
          {label}
        </h2>
      ) : null}
      <ul className="chat-rows">
        {items.map((c) => (
          <Row key={c.chat.id} c={c} now={now} />
        ))}
      </ul>
    </section>
  );
}

/** Words you sent the agent that wait for whichever chat checks in next: they are in no chat until one takes them. */
function WaitingRow({ run, name, now }: { run: Run; name: string; now: Date }) {
  const at = toDate(run.openedAt);
  return (
    <li>
      <Link to="/agent/$botKey/other" params={{ botKey: run.botKey }} search={{ run: run.id }} className="chat-row">
        <span className="light-slot">
          <LightShape state="quiet" />
        </span>
        <span className="chat-title">{run.summary.trim() || "Your message"}</span>
        <span className="chat-when num">{at ? shortWhen(at, now) : ""}</span>
        <span className="chat-line">Waits in Semper. The next chat {name} checks in from takes it.</span>
      </Link>
    </li>
  );
}

/** What the repeated work is called: a bot made in Semper has one job, and maybe no schedule (DECISIONS 370). */
export function jobsLabel(provider: string): string {
  return provider === LOCAL_PROVIDER ? "Jobs" : provider === SEMPER_PROVIDER ? "Its job" : "Scheduled jobs";
}

/**
 * An agent's page, for one with chats (DECISIONS 334): its conversations and
 * the jobs it repeats, needs you first, each a thread of its own. What you
 * sent that no chat took yet is on top, and what the agent did without saying
 * which chat it was in is under Other: Semper does not guess.
 */
export function ChatList({ bot, snap, now, sending, children }: { bot: Bot; snap: GetSnapshotResponse; now: Date; /** Sends on their way (PendingBubble). */ sending?: ReactNode; children?: ReactNode }) {
  const pages = useAgentChats(bot.botKey);
  // The snapshot's are the freshest; the pages add the older ones.
  const items = useMemo(() => {
    const recent = chatsOf(snap, bot.botKey);
    const known = new Set(recent.map((c) => c.id));
    const older = pages.data?.pages.flatMap((p) => p.chats).filter((c) => !known.has(c.id)) ?? [];
    return chatItems(snap, bot, [...recent, ...older]);
  }, [snap, bot, pages.data]);
  const jobs = items.filter((c) => c.chat.kind === ChatKind.JOB);
  const chats = items.filter((c) => c.chat.kind !== ChatKind.JOB);
  const loose = snap.openRuns.filter((r) => r.botKey === bot.botKey && r.chatId === "" && isOpen(r));
  const waits = loose.filter((r) => r.state === RunState.SENDING);
  const asks = looseAsks(snap, bot.botKey);
  const other = pages.data?.pages[0]?.other === true || asks.length > 0;
  const own = ownAccount(bot);
  return (
    <div className="chat-list">
      <div className="column">
        {waits.length > 0 ? (
          <ul className="chat-rows" aria-label="Waiting to be taken">
            {waits.map((r) => (
              <WaitingRow key={r.id} run={r} name={bot.name} now={now} />
            ))}
          </ul>
        ) : null}
        <Section id="chats-label" label={jobs.length > 0 ? "Chats" : undefined} items={chats} now={now} />
        <Section id="jobs-label" label={jobsLabel(bot.provider)} items={jobs} now={now} />
        {other ? (
          <ul className="chat-rows" aria-label={OTHER}>
            <li>
              <Link to="/agent/$botKey/other" params={{ botKey: bot.botKey }} className="chat-row" data-needs={asks.length > 0 || undefined}>
                <span className="light-slot">
                  <LightShape state={asks[0] ? rowLight(asks[0]) : loose.some((r) => r.state === RunState.RUNNING) ? "working" : "quiet"} />
                </span>
                <span className="chat-title">{OTHER}</span>
                <span className="chat-when" />
                <span className="chat-line">{asks[0] ? askPreview(asks[0]) : `Runs where ${bot.name} did not say which chat it was in.`}</span>
              </Link>
            </li>
          </ul>
        ) : null}
        {pages.hasNextPage ? (
          <div className="thread-older">
            <button type="button" className="button button-quiet" disabled={pages.isFetchingNextPage} onClick={() => void pages.fetchNextPage()}>
              {pages.isFetchingNextPage ? "Loading older chats" : "Load older chats"}
            </button>
          </div>
        ) : null}
        {own ? <p className="chat-own">{own}</p> : null}
        <NextRun bot={bot} now={now} />
        {sending}
        {children}
      </div>
    </div>
  );
}

/** Sends the list still shows: until the daemon says which run has them, where a row says so. */
export function stillSending(p: PendingSend): boolean {
  return p.phase === "holding" || p.phase === "failed" || !p.runId;
}
