import { useMemo, useState, type KeyboardEvent } from "react";
import { Link } from "@tanstack/react-router";
import { InterruptKind, SuggestionState, type Bot, type Interrupt } from "../gen/semper/v1/semper_pb";
import { AgentMark } from "../components/AgentMark";
import { AskBatch } from "../components/AskBatch";
import { AskBody, DONE_SHOWN_MS, DoneLine, answeredLine, askKeys, askService, canSetAside, isWaiting, useAsk, useRecentlyAnswered } from "../components/AskCard";
import { DegradedLine } from "../components/DegradedLine";
import { HookWaiting } from "../components/HookItem";
import { FirstRun } from "../components/FirstRun";
import { Launcher } from "../components/Launcher";
import { LightShape } from "../components/Light";
import { OpenInApp } from "../components/OpenInApp";
import { PinnedNotesLine } from "../components/PinnedNotes";
import { SendToButton } from "../components/SendTo";
import { AwayItem } from "../components/Away";
import { AsideButtons, AsideDoneLine, AsideStatus, asideBusy, useAsideKeys } from "../components/SetAside";
import { AddressChangeItem } from "../components/AddressChange";
import { ConnectionRequestItem, RanOutItem } from "../components/ConnectionRequest";
import { ToolChip } from "../components/ToolIcon";
import { Topbar } from "../components/Topbar";
import { Suggested } from "../components/Suggested";
import { asideActions, hiddenBySetAside } from "../lib/aside";
import { useAnswers } from "../lib/answers";
import { runBatch } from "../lib/askBatch";
import { chatTitle, chatsOf } from "../lib/chats";
import { onlyReports } from "../lib/ownBots";
import { connectedOnly } from "../lib/connections";
import { inAppLine } from "../lib/connector";
import { liveRequests } from "../lib/connectionRequests";
import { useAddressChanges, useConnectionRequests, useRanOutRequests, useRetryProvider, useSnapshot } from "../lib/data";
import { providerOf } from "../lib/handoff";
import { dueText, inboxWords, mayHaveExpired, rowLight, waiting, waitingApart } from "../lib/interrupts";
import { LIGHT_WORDS, type LightState } from "../lib/lights";
import { useCountdownClock, useNow } from "../lib/now";
import { providerName } from "../lib/proto";
import { askSource } from "../lib/sendTo";
import { useLocalAside, useSetAside } from "../lib/setaside";
import { useShell } from "../lib/shell";
import { toolsIn } from "../lib/tools";
import { LoadError, Loading } from "./Loading";

interface ItemProps {
  it: Interrupt;
  /** The agent, for its look (DECISIONS 145); undefined when the roster does not have it. */
  bot?: Bot;
  botName: string;
  provider: string;
  dutyName?: string;
  now: Date;
}

function ItemLink({ it, bot, botName, words, now, light }: { it: Interrupt; bot?: Bot; botName: string; words: { what: string; how: string }; now: Date; light: LightState }) {
  // Which of its chats asks (DECISIONS 334): an agent can be in several at once.
  const snap = useSnapshot();
  const chat = it.chatId ? snap.data?.chats.find((c) => c.botKey === it.botKey && c.id === it.chatId) : undefined;
  const tool = askService(it.ask) ?? toolsIn([it.title, ...it.details.map((d) => d.value)].join("\n"))[0];
  const body = (
    <>
      <span className="light-slot">
        <LightShape state={light} />
      </span>
      <span className="inbox-agent">
        {bot ? <AgentMark bot={bot} /> : null}
        {botName}
        {/* Not a second time what the card is about, or who it is from. */}
        {chat && ![botName, it.title.trim()].includes(chatTitle(chat)) ? <span className="inbox-chat">{chatTitle(chat)}</span> : null}
        <span className="sr-only">, {LIGHT_WORDS[light]}</span>
        {tool ? <ToolChip tool={tool} /> : null}
      </span>
      <span className="inbox-waited num">{dueText(it, now)}</span>
      <span className="inbox-what">{words.what}</span>
      {words.how ? <span className="inbox-how">{words.how}</span> : null}
    </>
  );
  // An ask opens the thread at its run; a missed deadline opens the agent's thread.
  return it.runId ? (
    <Link to="/run/$runId" params={{ runId: it.runId }} className="inbox-item">
      {body}
    </Link>
  ) : (
    <Link to="/agent/$botKey" params={{ botKey: it.botKey }} className="inbox-item">
      {body}
    </Link>
  );
}

function Item({ it, bot, botName, provider, dutyName, now }: ItemProps) {
  const snap = useSnapshot();
  let words = inboxWords(it, now, dutyName);
  // The person's own script (DECISIONS 353) reads nothing, so there is nobody to ask what happened.
  if (it.kind === InterruptKind.FAILED_RUN && bot && onlyReports(bot, chatsOf(snap.data, bot.botKey))) {
    words = { ...words, how: "What it printed is in its thread. This clears by itself when it works again." };
  }
  if (it.kind === InterruptKind.HOOK && it.hook) return <HookItem it={it} bot={bot} botName={botName} provider={provider} words={words} now={now} />;
  if (!it.ask) return <PlainItem it={it} bot={bot} botName={botName} provider={provider} words={words} now={now} />;
  return <AskItem it={it} bot={bot} botName={botName} provider={provider} words={words} now={now} />;
}

interface RowProps {
  it: Interrupt;
  bot?: Bot;
  botName: string;
  provider: string;
  words: { what: string; how: string };
  now: Date;
}

/** A row without an ask: a missed deadline, a question, a failed run. Not now, Dismiss and Mark as done under it, or S, X and M while it has focus. */
function PlainItem({ it, bot, botName, provider, words, now }: RowProps) {
  const local = useLocalAside(it.id);
  const asideKeys = useAsideKeys(it);
  const actions = asideActions(it);
  const handOver = bot && it.runId ? <SendToButton source={askSource(bot, it)} /> : null;
  // A blocked report that waits in the agent's own app says so, beside Open in Duet or Open in ChatGPT (DECISIONS 202).
  const inApp = inAppLine(providerOf(it.botKey), it.details);
  return (
    <li className="inbox-card" data-aside={actions.length > 0 || handOver ? true : undefined} onKeyDown={(e) => void (!asideBusy(local) && asideKeys(e))}>
      <ItemLink it={it} bot={bot} botName={botName} words={words} now={now} light={rowLight(it)} />
      {actions.length > 0 || local || handOver || inApp ? (
        <div className="inbox-ask">
          {local && local.phase !== "sent" ? <AsideStatus a={local} provider={provider} /> : null}
          {!asideBusy(local) && (actions.length > 0 || handOver || inApp) ? (
            <div className="ask-foot">
              {inApp ? <OpenInApp botKey={it.botKey} botName={botName} className="text-action" /> : null}
              {actions.length > 0 ? <AsideButtons it={it} /> : null}
              {handOver}
              {inApp ? <span className="ask-hint">{inApp}</span> : null}
            </div>
          ) : null}
        </div>
      ) : null}
    </li>
  );
}

/** A run's asks in one review, in one Inbox row (DECISIONS 206). */
function BatchItem({ asks, bot, botName, now, onOneByOne }: { asks: Interrupt[]; bot?: Bot; botName: string; now: Date; onOneByOne: () => void }) {
  const first = asks[0]!;
  return (
    <li className="inbox-card" data-ask="batch">
      <ItemLink it={first} bot={bot} botName={botName} words={{ what: `${asks.length} asks to approve or deny`, how: "" }} now={now} light={rowLight(first)} />
      <div className="inbox-ask">
        <AskBatch asks={asks} botName={botName} onOneByOne={onOneByOne} />
      </div>
    </li>
  );
}

/**
 * A hook's item (DECISIONS 218): a match that waits for a click shows what
 * the agent would get, with Send and Drop; a signed-out mailbox opens
 * Settings, Mailboxes. Nothing is sent without the click.
 */
function HookItem({ it, bot, botName, provider, words, now }: RowProps) {
  const local = useLocalAside(it.id);
  const asideKeys = useAsideKeys(it);
  const actions = asideActions(it);
  const shell = useShell();
  const h = it.hook!;
  const mailbox = h.face === "mailbox";
  const waits = h.face === "confirm" || h.face === "held";
  const light = rowLight(it);
  return (
    <li className="inbox-card" data-aside={true} onKeyDown={(e) => void (!asideBusy(local) && asideKeys(e))}>
      {mailbox ? (
        // A mailbox is no agent's: the row is not a link; its button opens Settings.
        <div className="inbox-item">
          <span className="light-slot">
            <LightShape state={light} />
          </span>
          <span className="inbox-agent">
            Mailboxes
            <span className="sr-only">, {LIGHT_WORDS[light]}</span>
          </span>
          <span className="inbox-waited num">{dueText(it, now)}</span>
          <span className="inbox-what">{words.what}</span>
          {words.how ? <span className="inbox-how">{words.how}</span> : null}
        </div>
      ) : (
        <ItemLink it={it} bot={bot} botName={botName} words={words} now={now} light={light} />
      )}
      <div className="inbox-ask">
        {local && local.phase !== "sent" ? <AsideStatus a={local} provider={provider} /> : null}
        {waits && !asideBusy(local) ? <HookWaiting hookId={h.hookId} eventIds={h.eventIds} botName={botName} /> : null}
        {!asideBusy(local) ? (
          <div className="ask-foot">
            {mailbox ? (
              <button type="button" className="button" onClick={() => shell.openSettingsAt("mailboxes")}>
                Open Mailboxes
              </button>
            ) : null}
            {actions.length > 0 ? <AsideButtons it={it} /> : null}
          </div>
        ) : null}
      </div>
    </li>
  );
}

/**
 * An Inbox row with an ask: answer it right here, with the same rows as the
 * thread, or say what to change in its box (DECISIONS 167); 1 to 9, R, S and
 * X while it has focus.
 */
function AskItem({ it, bot, botName, provider, words, now }: RowProps) {
  const state = useAsk(it.ask, it, provider);
  const local = useLocalAside(it.id);
  const asideKeys = useAsideKeys(it);
  const settable = canSetAside(state.view);
  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    if (settable && !asideBusy(local) && asideKeys(e)) return;
    askKeys(state)(e);
  };
  // With rows to pick from, the row says enough; the "how" line is for asks Semper cannot answer,
  // and for one past a deadline that is only Semper's guess (DECISIONS 273).
  const shown = state.view.kind === "cannot" || mayHaveExpired(it, now) ? words : { what: words.what, how: "" };
  return (
    <li className="inbox-card" data-ask={state.view.kind} onKeyDown={onKeyDown}>
      <ItemLink it={it} bot={bot} botName={botName} words={shown} now={now} light={isWaiting(state.view) ? rowLight(it) : "ran"} />
      <div className="inbox-ask">
        {local && asideBusy(local) ? (
          <AsideStatus a={local} provider={provider} />
        ) : (
          <>
            {local?.phase === "failed" ? <AsideStatus a={local} provider={provider} /> : null}
            {/* The row above already says why Semper cannot answer. */}
            <AskBody
              state={state}
              botKey={it.botKey}
              botName={botName}
              quietCannot
              aside={
                settable || bot ? (
                  <>
                    {settable ? <AsideButtons it={it} /> : null}
                    {bot ? <SendToButton source={askSource(bot, it)} /> : null}
                  </>
                ) : null
              }
            />
          </>
        )}
      </div>
    </li>
  );
}

/** Items you just set aside here: one line each for a few seconds, after they left the list. */
function RecentlySetAside({ open, names, providers }: { open: ReadonlySet<string>; names: ReadonlyMap<string, string>; providers: ReadonlyMap<string, string> }) {
  const { all } = useSetAside();
  const landed = all.filter((a) => a.phase === "sent" && !open.has(a.interruptId));
  const now = useCountdownClock(landed.length > 0);
  return (
    <>
      {landed
        .filter((a) => now.getTime() - a.at.getTime() < DONE_SHOWN_MS)
        .map((a) => (
          <li key={a.interruptId} className="inbox-card inbox-done">
            <span className="inbox-done-agent">{names.get(a.botKey) ?? a.botKey}</span>
            <AsideDoneLine a={a} provider={providers.get(a.botKey) ?? "its app"} />
          </li>
        ))}
    </>
  );
}

/** Answers you just gave here: one line each for a few seconds, after their items left the list. */
function RecentlyAnswered({ open, names }: { open: ReadonlySet<string>; names: ReadonlyMap<string, string> }) {
  const recent = useRecentlyAnswered(open);
  return (
    <>
      {recent.map((a) => (
        <li key={a.interruptId} className="inbox-card inbox-done">
          <span className="inbox-done-agent">{names.get(a.botKey) ?? a.botKey}</span>
          <DoneLine v={{ kind: "done", line: answeredLine(a), mine: true, at: a.at }} />
        </li>
      ))}
    </>
  );
}

/**
 * Suggested, under what needs you (DECISIONS 260): every agent's open
 * suggestions, quiet. A suggestion never needs you, so the count above does
 * not include them.
 */
function InboxSuggested() {
  const snap = useSnapshot();
  const keys = useMemo(() => (snap.data ? [...new Set(snap.data.suggestions.map((s) => s.botKey))] : []), [snap.data]);
  if (!snap.data || !snap.data.suggestions.some((s) => s.state === SuggestionState.OPEN)) return null;
  return (
    <>
      <h2 className="section-label" id="inbox-suggested">
        Suggested
      </h2>
      <Suggested botKeys={keys} showAgent openOnly heading="none" />
    </>
  );
}

/** The Inbox (`/`): everything that needs you, across agents, soonest deadline first. */
export function Inbox() {
  const snap = useSnapshot();
  const now = useNow();
  const { all: mine } = useAnswers();
  // Runs you chose to answer one at a time, for as long as the Inbox is open.
  const [oneByOne, setOneByOne] = useState<ReadonlySet<string>>(new Set());
  const retry = useRetryProvider();
  const setAside = useSetAside();
  // Items set aside since the last read leave at once; the next read has the daemon's word.
  const hidden = hiddenBySetAside(setAside.all, snap.dataUpdatedAt);
  const shownItems = snap.data ? waiting(snap.data).filter((i) => !hidden.has(i.id)) : [];
  // Platforms asking to connect (DECISIONS 283): needs-you items of their own, first, since a page waits on each.
  const requests = liveRequests(useConnectionRequests(), now);
  // Platforms whose address changed while they have a connection (DECISIONS 287): their agents cannot reach Semper until the person acts.
  const changes = useAddressChanges();
  const connector = requests.length + changes.length;
  // Requests that ran out before the person allowed them (DECISIONS 330): said, never counted.
  const ranOut = useRanOutRequests();

  let content;
  if (snap.isPending) content = <Loading />;
  else if (snap.isError || !snap.data) content = <LoadError error={snap.error} />;
  else {
    const data = snap.data;
    const items = shownItems;
    // What waited on a platform Semper does not read now: apart, never counted (DECISIONS 321).
    const apart = waitingApart(data)
      .map((p) => ({ ...p, items: p.items.filter((i) => !hidden.has(i.id)) }))
      .filter((p) => p.items.length > 0);
    const names = new Map(data.bots.map((b) => [b.botKey, b.name]));
    const bots = new Map(data.bots.map((b) => [b.botKey, b]));
    const providers = new Map(data.bots.map((b) => [b.botKey, providerName(b.provider)]));
    const duties = new Map(data.duties.map((d) => [d.id, d.name]));
    // Nothing connected: the first run offers every provider, and nothing can need you yet.
    const connected = connectedOnly(data.providers);
    const firstRun = connected.length === 0;
    content = firstRun && items.length === 0 && apart.length === 0 && connector === 0 && ranOut.length === 0 ? (
      <FirstRun />
    ) : (
      <>
        <DegradedLine providers={connected} onRetry={retry.isPending ? undefined : (p) => retry.mutate(p)} />
        <PinnedNotesLine />
        {firstRun ? <FirstRun /> : <Launcher variant="compact" />}
        <h2 className="section-label" id="inbox-needs">
          Needs you
        </h2>
        {items.length === 0 && connector === 0 ? (
          <>
            <ol className="inbox" aria-label="Just answered">
              <RecentlyAnswered open={new Set(items.map((i) => i.id))} names={names} />
              <RecentlySetAside open={new Set(items.map((i) => i.id))} names={names} providers={providers} />
            </ol>
            <p className="calm">Nothing needs you. When an agent asks for something, it shows up here.</p>
            <InboxSuggested />
          </>
        ) : (
          <ol className="inbox" aria-label="Needs you, soonest first">
            {requests.map((r) => (
              <ConnectionRequestItem key={r.provider} r={r} now={now} />
            ))}
            {changes.map((a) => (
              <AddressChangeItem key={a.id} a={a} now={now} />
            ))}
            <RecentlyAnswered open={new Set(items.map((i) => i.id))} names={names} />
            <RecentlySetAside open={new Set(items.map((i) => i.id))} names={names} providers={providers} />
            {items.map((it) => {
              // Two or more of one run's asks to approve or deny: one row, where the first of them stands.
              const batch = it.runId && !oneByOne.has(it.runId) ? runBatch(items, it.runId, mine) : [];
              if (batch.some((b) => b.id === it.id)) {
                if (batch[0]!.id !== it.id) return null;
                return (
                  <BatchItem
                    key={`batch-${it.runId}`}
                    asks={batch}
                    bot={bots.get(it.botKey)}
                    botName={names.get(it.botKey) ?? it.botKey}
                    now={now}
                    onOneByOne={() => setOneByOne((s) => new Set([...s, it.runId]))}
                  />
                );
              }
              return (
                <Item
                  key={it.id}
                  it={it}
                  bot={bots.get(it.botKey)}
                  botName={names.get(it.botKey) ?? it.botKey}
                  provider={providers.get(it.botKey) ?? "its app"}
                  dutyName={duties.get(it.dutyId)}
                  now={now}
                />
              );
            })}
          </ol>
        )}
        {ranOut.length > 0 ? (
          <ol className="inbox inbox-away" aria-label="Apps that did not connect">
            {ranOut.map((r) => (
              <RanOutItem key={r.id} r={r} now={now} />
            ))}
          </ol>
        ) : null}
        {apart.length > 0 ? (
          <ol className="inbox inbox-away" aria-label="Not connected">
            {apart.map((p) => (
              <AwayItem key={p.provider} apart={p} providers={data.providers} names={names} duties={duties} now={now} />
            ))}
          </ol>
        ) : null}
        {items.length > 0 || connector > 0 ? <InboxSuggested /> : null}
      </>
    );
  }

  const count = shownItems.length + connector;
  return (
    <>
      <Topbar>
        <div className="topbar-name">
          <h1>Inbox</h1>
          {snap.data ? (
            <span className="topbar-state num" data-tone={count > 0 ? "needs" : undefined}>
              {count === 0 ? "nothing needs you" : count === 1 ? "1 needs you" : `${count} need you`}
            </span>
          ) : null}
        </div>
      </Topbar>
      <div className="view-scroll">
        <div className="column page">{content}</div>
      </div>
    </>
  );
}
