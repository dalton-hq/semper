import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Link, useParams } from "@tanstack/react-router";
import { ProviderHealth, type ConnectorReach, type ProviderStatus } from "../gen/semper/v1/semper_pb";
import { asleepLine, platformFor, stoppedSidebarLine } from "../lib/connections";
import { isConnectorProvider } from "../lib/connector";
import { reachLine, reachState } from "../lib/reach";
import { providerName, toDate } from "../lib/proto";
import type { ActiveItem } from "../lib/active";
import { isAway, workingNow } from "../lib/agents";
import { SEMPER_PROVIDER } from "../lib/bots";
import { foldedChats, type ChatItem } from "../lib/chats";
import { starLabel, type FavoriteItem, type FavoriteTarget } from "../lib/favorites";
import type { SidebarVersion } from "../lib/version";
import { groupMarkBot, type QuickGroup, type SidebarGroup } from "../lib/groups";
import { LIGHT_WORDS, type LightState } from "../lib/lights";
import type { SidebarAgent, SidebarGroups } from "../lib/sidebar";
import { ago, shortWhen } from "../lib/time";
import { AgentMark } from "./AgentMark";
import { ConnectionLogo, MonogramTile } from "./ConnectionLogo";
import { PlusGlyph, SearchGlyph, SidebarGlyph, StarGlyph } from "./Icons";
import { Kbd } from "./Kbd";
import { LightShape } from "./Light";
import { Wordmark } from "./Wordmark";

/** Stars or unstars an agent or a saved group. */
type OnStar = (target: FavoriteTarget, starred: boolean) => void;

interface Props {
  /** Agents and group chats that work or need you, needs you first (DECISIONS 186). They are not in Favorites, Groups or Agents. */
  active?: readonly ActiveItem[];
  /** Starred agents and groups, in the order starred (DECISIONS 114). They are not in groups or saved. */
  favorites?: readonly FavoriteItem[];
  /** Stars and unstars from a row. Without it, rows have no star. */
  onStar?: OnStar;
  /** Why the last star or unstar was refused, if it was. */
  starError?: string;
  groups: SidebarGroups;
  /** Saved groups: the ones in use, and archived ones apart. */
  saved?: { active: readonly SidebarGroup[]; archived: readonly SidebarGroup[] };
  /** Quick groups: messages sent to several agents this week, newest first (DECISIONS 146). */
  quick?: readonly QuickGroup[];
  /** Open items in the Inbox. */
  inboxCount: number;
  /** Updates since the person last looked (DECISIONS 149): quiet text, never the needs-you hue. */
  updatesCount?: number;
  providers: readonly ProviderStatus[];
  /** Whether each platform that reports to Semper can reach it (DECISIONS 301): its words come from here, never from Semper's own reads. */
  reach?: readonly ConnectorReach[];
  now: Date;
  /** Hides the sidebar (or closes the drawer). */
  onHide: () => void;
  /** Called after a link is followed, so the drawer can close. */
  onNavigate?: () => void;
  onJump?: () => void;
  /** Opens the Settings window. */
  onSettings: () => void;
  /** Opens Stop all's review (DECISIONS 204). */
  onStopAll?: () => void;
  /** The Settings window is open. */
  settingsOpen?: boolean;
  /** The screens show the demo source. */
  demo?: boolean;
  /** Lab mode's words (DECISIONS 235): this Semper is the local lab's scratch one. */
  lab?: string;
  /** A newer Semper is out (DECISIONS 157): its line and the release page, or the click that restarts into it (406). */
  newRelease?: SidebarVersion;
  onUpdate?: () => void;
}

/**
 * One honest line per provider: fine and when it was checked, or what is wrong.
 * Quiet: fine, but worth one line, such as agents that sleep.
 */
export function providerLine(p: ProviderStatus, now: Date, reach?: ConnectorReach): { text: string; ok: boolean; quiet?: boolean; light?: LightState } {
  const name = providerName(p.provider);
  const polled = toDate(p.lastPollAt);
  // Semper stopped calling it, or one kind of its calls (DECISIONS 180, 181).
  const stopped = stoppedSidebarLine(p);
  if (stopped) return { text: stopped.text, ok: false, light: stopped.light };
  switch (p.health) {
    case ProviderHealth.ASLEEP:
      return { text: asleepLine(p), ok: true, quiet: true };
    case ProviderHealth.AUTH_EXPIRED:
      if (p.provider === "hermes" || p.provider === "claude") return { text: `${name} refused Semper's key. Connect it again in Settings.`, ok: false };
      return { text: `${name} sign-in expired. Open the ${name} app.`, ok: false };
    case ProviderHealth.DISCONNECTED:
      return { text: `Semper cannot reach ${name}.`, ok: false };
    case ProviderHealth.DEGRADED:
      return { text: `${name} is slow to answer. What you see may be out of date.`, ok: false };
  }
  // A platform that reports to Semper (DECISIONS 301): Semper's own read of
  // its adapter says nothing of the platform. Only what reached Semper does.
  if (isConnectorProvider(p.provider)) {
    const r = reachLine(reach, now);
    if (r?.blocked) return r.light === "failed" ? { text: r.text, ok: false, light: "failed" } : { text: r.text, ok: true, quiet: true, light: r.light };
    return { text: `${name}, ${reachState(reach, now)}`, ok: true };
  }
  return { text: polled ? `${name}, checked ${ago(polled, now)}` : `${name}, not checked yet`, ok: true };
}

/** A provider's state in a few words after its name, for its button's label and title: "connected, checked 4 s ago", "sign-in expired". */
export function providerState(p: ProviderStatus, now: Date, reach?: ConnectorReach): string {
  const polled = toDate(p.lastPollAt);
  switch (p.health) {
    case ProviderHealth.STOPPED:
      return p.reason === "remote" ? "switched off" : p.reason === "refused" ? "stopped" : "not started";
    case ProviderHealth.AUTH_EXPIRED:
      return p.provider === "hermes" || p.provider === "claude" ? "key refused" : "sign-in expired";
    case ProviderHealth.DISCONNECTED:
      return "cannot be reached";
    case ProviderHealth.DEGRADED:
      return "slow to answer";
    case ProviderHealth.ASLEEP:
      return "asleep";
  }
  // Never "connected" for a platform that reports to Semper: only what reached it (DECISIONS 301).
  if (isConnectorProvider(p.provider)) return reachState(reach, now);
  return polled ? `connected, checked ${ago(polled, now)}` : "connected, not checked yet";
}

/**
 * A row's star (DECISIONS 114): a quiet tool icon beside the row's link. It
 * shows on hover and on keyboard focus, and stays when starred. Never a light.
 */
function StarButton({ name, starred, onClick }: { name: string; starred: boolean; onClick: () => void }) {
  const label = starLabel(name, starred);
  return (
    <button type="button" className="sb-star" aria-label={label} title={label} onClick={onClick}>
      <StarGlyph filled={starred} />
    </button>
  );
}

interface RowStar {
  starred?: boolean;
  onStar?: OnStar;
}

/**
 * An agent's chats under its row (DECISIONS 334): the ones that need you, then
 * the ones at work, then the newest, a line each. A few, and the rest on a
 * click; the one on screen always shows.
 */
function ChatRows({ name, chats, now, onNavigate }: { name: string; chats: readonly ChatItem[]; now: Date; onNavigate?: () => void }) {
  const [all, setAll] = useState(false);
  const on = useParams({ strict: false });
  const shown = all ? chats : foldedChats(chats, on.botKey === chats[0]?.chat.botKey ? on.chatId : undefined);
  const more = chats.length - shown.length;
  return (
    <ul className="sb-chats" aria-label={`${name}'s chats`}>
      {shown.map((c) => (
        <li key={c.chat.id}>
          <Link
            to="/agent/$botKey/chat/$chatId"
            params={{ botKey: c.chat.botKey, chatId: c.chat.id }}
            className="sb-chat"
            activeOptions={{ exact: true, includeSearch: false }}
            data-needs={c.needs > 0 || undefined}
            title={c.title}
            onClick={onNavigate}
          >
            <span className="light-slot">
              <LightShape state={c.light} />
            </span>
            <span className="sb-chat-title">{c.title}</span>
            <span className="sb-agent-when num">{c.when ? shortWhen(c.when, now) : ""}</span>
            <span className="sr-only">, {c.lightWords}</span>
          </Link>
        </li>
      ))}
      {more > 0 || all ? (
        <li>
          <button type="button" className="sb-chat-more" aria-expanded={all} onClick={() => setAll((v) => !v)}>
            {all ? "Show fewer" : `Show ${more} more`}
          </button>
        </li>
      ) : null}
    </ul>
  );
}

function AgentRow({ a, now, onNavigate, starred = false, onStar }: { a: SidebarAgent; now: Date; onNavigate?: () => void } & RowStar) {
  const needs = a.needs > 0;
  // Not under one Semper does not read, or one hidden in its app: their rows are folded away and quiet.
  const chats = isAway(a.bot) || a.bot.hidden ? [] : (a.own ?? []);
  return (
    <li className="sb-item" data-starred={starred || undefined}>
      <Link
        to="/agent/$botKey"
        params={{ botKey: a.bot.botKey }}
        className="sb-agent"
        data-needs={needs || undefined}
        // With chats, the row is its own page: the chat on screen is marked under it.
        activeOptions={chats.length > 0 ? { exact: true } : undefined}
        onClick={onNavigate}
      >
        <span className="light-slot">
          <LightShape state={a.light} />
        </span>
        <span className="sb-agent-name">
          <AgentMark bot={a.bot} members={a.members} />
          {a.bot.name}
        </span>
        <span className="sb-agent-when num">{a.when ? shortWhen(a.when, now) : ""}</span>
        <span className="sb-agent-preview">{starred && isAway(a.bot) ? "Not connected" : a.preview}</span>
        {/* One signal per row: the light says it needs you; a number only when two or more wait. */}
        {a.needs > 1 ? (
          <span className="count count-quiet num" aria-hidden="true">
            {a.needs}
          </span>
        ) : null}
        <span className="sr-only">
          {a.bot.isGroup ? ", group chat" : ""}
          {needs ? `, ${a.needs === 1 ? "1 thing needs you" : `${a.needs} things need you`}` : `, ${a.lightWords}`}
        </span>
      </Link>
      {onStar ? <StarButton name={a.bot.name} starred={starred} onClick={() => onStar({ botKey: a.bot.botKey }, !starred)} /> : null}
      {chats.length > 0 ? <ChatRows name={a.bot.name} chats={chats} now={now} onNavigate={onNavigate} /> : null}
    </li>
  );
}

function GroupRow({ g, onNavigate, starred = false, onStar }: { g: SidebarGroup; onNavigate?: () => void } & RowStar) {
  const needs = g.needs > 0;
  return (
    <li className="sb-item" data-starred={starred || undefined}>
      <Link to="/group/$groupId" params={{ groupId: g.group.id }} className="sb-agent sb-group" data-needs={needs || undefined} onClick={onNavigate}>
        <span className="light-slot">
          <LightShape state={g.light} />
        </span>
        <span className="sb-agent-name">
          <AgentMark bot={groupMarkBot(g.group.name)} members={g.members} />
          {g.group.name}
        </span>
        <span className="sb-agent-preview num">{g.count === 1 ? "1 agent" : `${g.count} agents`}</span>
        {g.needs > 1 ? (
          <span className="count count-quiet num" aria-hidden="true">
            {g.needs}
          </span>
        ) : null}
        <span className="sr-only">
          , saved group{needs ? `, ${g.needs === 1 ? "1 thing needs you" : `${g.needs} things need you`}` : `, ${LIGHT_WORDS[g.light]}`}
        </span>
      </Link>
      {onStar ? <StarButton name={g.group.name} starred={starred} onClick={() => onStar({ groupId: g.group.id }, !starred)} /> : null}
    </li>
  );
}

/** A quick group (DECISIONS 146): who the message went to, the message, when. It opens the message's own page. No star: Save as group keeps one. */
function QuickRow({ q, now, onNavigate }: { q: QuickGroup; now: Date; onNavigate?: () => void }) {
  const needs = q.needs > 0;
  const count = q.batch.sends.length;
  return (
    <li className="sb-item">
      <Link to="/sent/$batchId" params={{ batchId: q.batch.id }} className="sb-agent sb-quick" data-needs={needs || undefined} onClick={onNavigate}>
        <span className="light-slot">
          <LightShape state={q.light} />
        </span>
        <span className="sb-agent-name">
          <AgentMark bot={groupMarkBot(q.name)} members={q.members} />
          {q.name}
        </span>
        <span className="sb-agent-when num">{q.at ? shortWhen(q.at, now) : ""}</span>
        <span className="sb-agent-preview">{q.text}</span>
        <span className="sr-only">
          , quick group to {count} agents{needs ? `, ${q.needs === 1 ? "1 thing needs you" : `${q.needs} things need you`}` : `, ${LIGHT_WORDS[q.light]}`}
        </span>
      </Link>
    </li>
  );
}

/**
 * One kind of group under Groups, with where it lives (DECISIONS 146): "Group
 * chats, in their own app", "Saved groups, in Semper", "Quick groups, this week".
 */
function Kind({ id, label, where, children }: { id: string; label: string; where: string; children: ReactNode }) {
  return (
    <div className="sb-kind">
      <h3 className="sb-kind-label" id={id}>
        <span>{label}</span>
        <span className="sb-kind-where">{where}</span>
      </h3>
      {children}
    </div>
  );
}

/** The two ways to make a group, each with one quiet line on what it makes (DECISIONS 146). */
const MAKE = [
  { to: "/groups/new", label: "New group", hint: "Saved, to message again" },
  { to: "/new", search: { several: 1 as const }, label: "Quick group", hint: "Pick agents, send one message" },
] as const;

/**
 * A quiet plus beside the Groups heading that opens the ways to make a group.
 * One small control instead of two rows, so the section shows groups, not
 * actions. Escape, a pick or a click outside closes it.
 */
function MakeGroupMenu({ onNavigate }: { onNavigate?: () => void }) {
  const [open, setOpen] = useState(false);
  const menuId = useId();
  const wrap = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      if (!wrap.current?.contains(e.target as Node)) setOpen(false);
    };
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [open]);
  const close = () => {
    setOpen(false);
    onNavigate?.();
  };
  return (
    <div className="sb-make" ref={wrap}>
      <button
        ref={button}
        type="button"
        className="icon-button sb-make-button"
        aria-label="Make a group"
        title="Make a group"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => setOpen((o) => !o)}
      >
        <PlusGlyph />
      </button>
      {open ? (
        <ul
          className="mode-menu sb-make-menu"
          id={menuId}
          role="menu"
          aria-label="Make a group"
          onKeyDown={(e) => {
            if (e.key === "Escape") {
              e.preventDefault();
              e.stopPropagation();
              setOpen(false);
              button.current?.focus();
            }
          }}
        >
          {MAKE.map((m, i) => (
            <li key={m.label} role="none">
              <Link to={m.to} search={"search" in m ? m.search : undefined} role="menuitem" autoFocus={i === 0} onClick={close}>
                <span className="sb-make-name">{m.label}</span>
                <span className="sb-make-hint">{m.hint}</span>
              </Link>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}

/** Groups fold by default when they hold more rows than this. */
const GROUPS_FOLD = 12;

/**
 * Groups (DECISIONS 146): every kind of group in one place, each kind named
 * with where it lives, so they are not taken for one another. A
 * platform's own group chats, Semper's saved groups (one
 * message to each agent's own chat, kept), and quick groups (a message sent
 * to several agents this week, gone on its own unless saved). The plus
 * beside the heading makes one, each way saying what it makes.
 */
function GroupsSection({
  chats,
  saved,
  quick,
  now,
  onNavigate,
  onStar,
}: {
  chats: readonly SidebarAgent[];
  saved: NonNullable<Props["saved"]>;
  quick: readonly QuickGroup[];
  now: Date;
  onNavigate?: () => void;
  onStar?: OnStar;
}) {
  const rows = chats.length + saved.active.length + quick.length;
  return (
    <div className="sb-groups-wrap">
      <MakeGroupMenu onNavigate={onNavigate} />
    <details className="sb-groups" open={rows <= GROUPS_FOLD} role="group" aria-label="Groups">
      <summary className="sb-label">Groups</summary>
      {chats.length > 0 ? (
        <Kind id="sb-kind-chats" label="Group chats" where="in their own app">
          <ul className="sb-list" aria-label="Group chats">
            {chats.map((a) => (
              <AgentRow key={a.bot.botKey} a={a} now={now} onNavigate={onNavigate} onStar={onStar} />
            ))}
          </ul>
        </Kind>
      ) : null}
      {saved.active.length > 0 || saved.archived.length > 0 ? (
        <Kind id="sb-kind-saved" label="Saved groups" where="in Semper">
          <ul className="sb-list" aria-label="Saved groups">
            {saved.active.map((g) => (
              <GroupRow key={g.group.id} g={g} onNavigate={onNavigate} onStar={onStar} />
            ))}
          </ul>
          {saved.archived.length > 0 ? (
            <details className="sb-hidden">
              <summary>Archived groups ({saved.archived.length})</summary>
              <ul className="sb-list" aria-label="Archived groups">
                {saved.archived.map((g) => (
                  <GroupRow key={g.group.id} g={g} onNavigate={onNavigate} />
                ))}
              </ul>
            </details>
          ) : null}
        </Kind>
      ) : null}
      {quick.length > 0 ? (
        <Kind id="sb-kind-quick" label="Quick groups" where="this week">
          <ul className="sb-list" aria-label="Quick groups">
            {quick.map((q) => (
              <QuickRow key={q.batch.id} q={q} now={now} onNavigate={onNavigate} />
            ))}
          </ul>
        </Kind>
      ) : null}
    </details>
    </div>
  );
}

/** Active (DECISIONS 186): what works or needs you now, each with the row it has below. A starred one keeps its filled star. */
function ActiveSection({
  active,
  now,
  onNavigate,
  onStar,
  onStopAll,
}: {
  active: readonly ActiveItem[];
  now: Date;
  onNavigate?: () => void;
  onStar?: OnStar;
  onStopAll?: () => void;
}) {
  // Stop all sits by the list of what works (DECISIONS 204), only while something does.
  const working = active.some(({ agent }) => workingNow(agent.bot));
  return (
    <>
      <div className="sb-label-row">
        <h2 className="sb-label" id="sb-active">
          Active
        </h2>
        {onStopAll && working ? (
          <button type="button" className="sb-label-action" aria-haspopup="dialog" title="Review every agent working now, then stop them" onClick={onStopAll}>
            Stop all
          </button>
        ) : null}
      </div>
      <ul className="sb-list" aria-labelledby="sb-active">
        {active.map(({ agent, starred }) => (
          <AgentRow key={agent.bot.botKey} a={agent} now={now} onNavigate={onNavigate} starred={starred} onStar={onStar} />
        ))}
      </ul>
    </>
  );
}

/** Where the agents went when none is left under Agents. */
function noAgentsLine(active: readonly ActiveItem[], favorites: readonly FavoriteItem[], away: number): string {
  const inActive = active.some((a) => !a.agent.bot.isGroup);
  const inFavorites = favorites.some((f) => f.kind === "agent" && !f.agent.bot.isGroup);
  if (inActive && inFavorites) return "Every agent is in Active or Favorites.";
  if (inActive) return "Every agent is in Active.";
  if (inFavorites) return "Every agent is in Favorites.";
  if (away > 0) return "Semper reads none of your agents now.";
  return "No agents yet.";
}

/** Favorites (DECISIONS 114): starred agents and groups, each with the row it has below, in the order starred. */
function FavoritesSection({ favorites, now, onNavigate, onStar }: { favorites: readonly FavoriteItem[]; now: Date; onNavigate?: () => void; onStar?: OnStar }) {
  return (
    <>
      <h2 className="sb-label" id="sb-favorites">
        Favorites
      </h2>
      <ul className="sb-list" aria-labelledby="sb-favorites">
        {favorites.map((f) =>
          f.kind === "agent" ? (
            <AgentRow key={f.agent.bot.botKey} a={f.agent} now={now} onNavigate={onNavigate} starred onStar={onStar} />
          ) : (
            <GroupRow key={f.group.group.id} g={f.group} onNavigate={onNavigate} starred onStar={onStar} />
          ),
        )}
      </ul>
    </>
  );
}

/** The sidebar: the wordmark, the Inbox, what is active, favorites, the groups, the agents, and the provider at the bottom. */
export function Sidebar({
  active = [],
  favorites = [],
  onStar,
  starError,
  groups,
  saved,
  quick = [],
  inboxCount,
  updatesCount = 0,
  providers,
  now,
  onHide,
  onNavigate,
  onJump,
  onSettings,
  onStopAll,
  settingsOpen = false,
  demo = false,
  lab,
  newRelease,
  onUpdate,
  reach = [],
}: Props) {
  const reachOf = (provider: string) => reach.find((r) => r.provider === provider);
  // Semper's own bots are not a connection: the foot has them only when something is wrong.
  const conns = providers.filter((p) => p.provider !== SEMPER_PROVIDER || !providerLine(p, now).ok);
  return (
    <nav className="sidebar" aria-label="Agents and views">
      <div className="sb-head">
        <Link to="/" className="sb-logo" aria-label="Semper, go to the Inbox" onClick={onNavigate}>
          <Wordmark width={100} />
        </Link>
        <div className="sb-head-actions">
          {onJump ? (
            <button type="button" className="icon-button sb-search" aria-label="Jump to an agent (⌘K)" title="Jump to an agent (⌘K)" onClick={onJump}>
              <SearchGlyph />
            </button>
          ) : null}
          <button type="button" className="icon-button sidebar-close" aria-label="Hide agents" onClick={onHide}>
            <SidebarGlyph />
          </button>
        </div>
      </div>

      <div className="sb-nav">
        <Link to="/new" className="sb-new" onClick={onNavigate}>
          New chat
          <Kbd>⇧⌘O</Kbd>
        </Link>
        <Link to="/" className="sb-link" activeOptions={{ exact: true }} onClick={onNavigate}>
          Inbox
          {inboxCount > 0 ? (
            <span className="count num" aria-label={inboxCount === 1 ? "1 needs you" : `${inboxCount} need you`}>
              {inboxCount}
            </span>
          ) : null}
        </Link>
        <Link to="/updates" className="sb-link" onClick={onNavigate}>
          Updates
          {updatesCount > 0 ? (
            <span className="count count-quiet num" aria-label={updatesCount === 1 ? "1 new" : `${updatesCount} new`}>
              {updatesCount}
            </span>
          ) : null}
        </Link>
        {/* What you did: every answer, stop and send (DECISIONS 207). */}
        <Link to="/history" className="sb-link" onClick={onNavigate}>
          History
        </Link>
      </div>

      <div className="sb-scroll">
        {starError ? (
          <p className="sb-star-error" role="alert">
            {starError}
          </p>
        ) : null}
        {active.length > 0 ? <ActiveSection active={active} now={now} onNavigate={onNavigate} onStar={onStar} onStopAll={onStopAll} /> : null}
        {favorites.length > 0 ? <FavoritesSection favorites={favorites} now={now} onNavigate={onNavigate} onStar={onStar} /> : null}
        <GroupsSection
          chats={groups.chats}
          saved={saved ?? { active: [], archived: [] }}
          quick={quick}
          now={now}
          onNavigate={onNavigate}
          onStar={onStar}
        />
        <div className="sb-label-row">
          <h2 className="sb-label" id="sb-agents">
            Agents
          </h2>
          {/* A bot of your own, in Semper (DECISIONS 339). */}
          <Link to="/bots/new" className="sb-label-action" title="Make a bot of your own, in Semper" onClick={onNavigate}>
            New bot
          </Link>
        </div>
        {groups.agents.length === 0 ? (
          <p className="sb-label">{noAgentsLine(active, favorites, groups.away.length)}</p>
        ) : (
          <ul className="sb-list" aria-labelledby="sb-agents">
            {groups.agents.map((a) => (
              <AgentRow key={a.bot.botKey} a={a} now={now} onNavigate={onNavigate} onStar={onStar} />
            ))}
          </ul>
        )}
        {groups.away.length > 0 ? (
          <details className="sb-hidden">
            <summary>Not connected ({groups.away.length})</summary>
            <ul className="sb-list" aria-label="Not connected">
              {groups.away.map((a) => (
                <AgentRow key={a.bot.botKey} a={a} now={now} onNavigate={onNavigate} onStar={onStar} />
              ))}
            </ul>
          </details>
        ) : null}
        {groups.hidden.length > 0 ? (
          <details className="sb-hidden">
            <summary>Hidden in their own app ({groups.hidden.length})</summary>
            <ul className="sb-list" aria-label="Hidden in their own app">
              {groups.hidden.map((a) => (
                <AgentRow key={a.bot.botKey} a={a} now={now} onNavigate={onNavigate} onStar={onStar} />
              ))}
            </ul>
          </details>
        ) : null}
      </div>

      <div className="sb-foot">
        {conns.length === 0 ? (
          <p className="sb-provider">{providers.length === 0 ? "No provider connected." : "Only your own bots. Connect more in Settings."}</p>
        ) : (
          <>
            {/* Words only for a provider with a problem, or a quiet line worth saying: agents asleep. */}
            {conns.map((p) => {
              const line = providerLine(p, now, reachOf(p.provider));
              if (line.ok && !line.quiet) return null;
              return (
                <p key={p.provider} className="sb-provider num" data-tone={line.ok ? undefined : "alert"} role="status">
                  <span className="light-slot">
                    <LightShape state={line.light ?? (line.ok ? "quiet" : "failed")} />
                  </span>
                  <span>{line.text}</span>
                </p>
              );
            })}
            {/* Every connected provider as its quiet tile and name (DECISIONS 173); its state is its label and title. */}
            <ul className="sb-conns" aria-label="Connections">
              {conns.map((p) => {
                const platform = platformFor(p.provider);
                const ok = providerLine(p, now, reachOf(p.provider)).ok;
                const name = providerName(p.provider);
                const label = `${name}: ${providerState(p, now, reachOf(p.provider))}`;
                return (
                  <li key={p.provider}>
                    <button type="button" className="sb-conn num" data-tone={ok ? undefined : "alert"} aria-label={label} title={label} onClick={onSettings}>
                      {platform ? <ConnectionLogo platform={platform} variant="inline" /> : <MonogramTile letters={providerName(p.provider).charAt(0).toUpperCase()} />}
                      <span className="sb-conn-name">{name}</span>
                    </button>
                  </li>
                );
              })}
            </ul>
          </>
        )}
        {demo ? <p className="sb-provider sb-demo">Demo data. Replies are scripted.</p> : null}
        {lab ? (
          <p className="sb-provider sb-demo" title={lab}>
            Lab: a scratch Semper, not your real one.
          </p>
        ) : null}
        {/* A newer Semper: one quiet row, never the needs-you hue (DECISIONS 157). It opens the release page in the browser. */}
        {!newRelease ? null : "restart" in newRelease ? (
          <button
            type="button"
            className="sb-version"
            disabled={newRelease.busy}
            title="Semper closes and opens again on the new version. It takes about ten seconds."
            onClick={onUpdate}
          >
            {newRelease.line}
          </button>
        ) : (
          <a className="sb-version" href={newRelease.url} target="_blank" rel="noreferrer" title="See it on GitHub. Settings, Version says how to update.">
            {newRelease.line}
          </a>
        )}
        <button type="button" className="sb-link" aria-haspopup="dialog" aria-expanded={settingsOpen} onClick={onSettings}>
          Settings
          <Kbd>⌘,</Kbd>
        </button>
      </div>
    </nav>
  );
}
