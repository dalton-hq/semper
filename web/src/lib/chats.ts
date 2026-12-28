// An agent's chats (DECISIONS 334): each conversation with it, and each job it
// repeats, is one thread. Their order, light, title and line. Pure. Not to be
// taken for Grok Bot's group chats (SidebarGroups.chats), which are agents.
import { ChatKind, type Bot, type Chat, type GetSnapshotResponse, type Interrupt } from "../gen/semper/v1/semper_pb";
import { isAway } from "./agents";
import { SEMPER_PROVIDER } from "./bots";
import { LOCAL_PROVIDER, onlyReports } from "./ownBots";
import { askPreview, rowLight, waiting } from "./interrupts";
import { LIGHT_WORDS, type LightState } from "./lights";
import { providerName, toDate } from "./proto";
import { runLight, waitsForAgent } from "./runs";
import { isReported } from "./official";
import { CONNECTOR_PLATFORMS } from "./connector";

/** How many of its chats an agent's row in the sidebar lists before "Show more". */
export const SIDEBAR_CHATS = 4;

export interface ChatItem {
  chat: Chat;
  title: string;
  light: LightState;
  /** What the light means. */
  lightWords: string;
  /** What it asks, does, or last did, in one line. */
  line: string;
  when: Date | undefined;
  /** Open items in the Inbox from this chat. */
  needs: number;
}

/** What the runs that named no chat are under. */
export const OTHER = "Other";

/** What a chat is called: its title, else what it is. */
export function chatTitle(chat: Pick<Chat, "title" | "kind">): string {
  return chat.title.trim() || (chat.kind === ChatKind.JOB ? "A scheduled job" : "Untitled chat");
}

/** The chats of one agent the snapshot holds: its newest, and every one at work. */
export function chatsOf(snap: Pick<GetSnapshotResponse, "chats"> | undefined, botKey: string): Chat[] {
  return snap?.chats.filter((c) => c.botKey === botKey) ?? [];
}

/** The name of one of an agent's chats, by its id; one the snapshot no longer holds is an older one. */
export function nameOfChat(snap: Pick<GetSnapshotResponse, "chats"> | undefined, botKey: string, id: string): string {
  if (!id) return OTHER;
  const c = snap?.chats.find((x) => x.botKey === botKey && x.id === id);
  return c ? chatTitle(c) : "An older chat";
}

/** What waits for you from an agent's runs in no chat. */
export function looseAsks(snap: GetSnapshotResponse, botKey: string): Interrupt[] {
  return waiting(snap).filter((i) => i.botKey === botKey && i.chatId === "" && i.runId !== "");
}

/** One chat as a row. `asks`: what waits for you from its agent. */
export function chatItem(chat: Chat, asks: readonly Interrupt[], away = false): ChatItem {
  const mine = away ? [] : asks.filter((i) => i.botKey === chat.botKey && i.chatId === chat.id);
  const run = chat.lastRun;
  const base = { chat, title: chatTitle(chat), when: toDate(chat.lastActivityAt), needs: mine.length };
  if (mine[0]) {
    const light = rowLight(mine[0]);
    const asks = askPreview(mine[0]);
    // A chat that is only its question has it as its title already.
    return { ...base, light, lightWords: LIGHT_WORDS[light], line: asks === base.title ? "Waits for your answer." : asks };
  }
  if (!run) return { ...base, light: "quiet", lightWords: "nothing ran yet", line: "" };
  if (waitsForAgent(run)) return { ...base, light: "quiet", lightWords: "has not taken your words yet", line: away ? run.summary : "Your words wait until it checks in here." };
  const light = runLight(run);
  // What it asked is answered, set aside, or was on a platform that is gone: nothing of it waits.
  if (light === "needs" || (away && light === "working")) return { ...base, light: "quiet", lightWords: "quiet", line: run.summary };
  const words: Partial<Record<LightState, string>> = { working: "working", failed: "last run failed", ran: "last run reported back" };
  // At its check-in all it said is what the chat is called.
  const line = light === "working" && run.summary === `Checked in: ${base.title}` ? "Working on it." : run.summary;
  return { ...base, light, lightWords: words[light] ?? "last run ended without a report", line };
}

function rank(c: ChatItem): number {
  return c.needs > 0 ? 0 : c.light === "working" ? 1 : 2;
}

/** Needs you, then working, then the newest. Returns a new list. */
export function orderChats(list: readonly ChatItem[]): ChatItem[] {
  return [...list].sort((a, b) => rank(a) - rank(b) || (b.when?.getTime() ?? 0) - (a.when?.getTime() ?? 0) || a.title.localeCompare(b.title));
}

/** An agent's chats as rows, in order. `list`: the ones to show, the snapshot's by default. */
export function chatItems(snap: GetSnapshotResponse, bot: Bot, list: readonly Chat[] = chatsOf(snap, bot.botKey)): ChatItem[] {
  const asks = waiting(snap);
  return orderChats(list.map((c) => chatItem(c, asks, isAway(bot))));
}

/** Whether a chat holds the words, as the daemon finds them (engine.FindChats): each in its title or its agent's name, one at least in the title. */
export function holdsWords(query: string, title: string, agent: string): boolean {
  const words = query.toLowerCase().split(/[^\p{L}\p{N}\p{M}]+/u).filter(Boolean);
  const [t, a] = [title.toLowerCase(), agent.toLowerCase()];
  return words.some((w) => t.includes(w)) && words.every((w) => t.includes(w) || a.includes(w));
}

/**
 * Chats a search found, as rows in the order they came (DECISIONS 379): the
 * snapshot's copy of one where it has it, which is the freshest. The one
 * thread of a script that has the script's own name is that script's row.
 */
export function foundChatItems(snap: GetSnapshotResponse, found: readonly Chat[]): ChatItem[] {
  const asks = waiting(snap);
  return found.flatMap((c) => {
    const bot = snap.bots.find((b) => b.botKey === c.botKey);
    const mine = chatsOf(snap, c.botKey);
    if (bot && chatTitle(c) === bot.name && oneThread(bot, mine)) return [];
    return [chatItem(mine.find((x) => x.id === c.id) ?? c, asks, bot ? isAway(bot) : false)];
  });
}

/** The rows the sidebar shows folded: the first few, and the one on screen wherever it is. */
export function foldedChats(items: readonly ChatItem[], open: string | undefined, max = SIDEBAR_CHATS): ChatItem[] {
  // "Show 1 more" takes the room of the one it hides.
  if (items.length <= max + 1) return [...items];
  return items.filter((c, i) => i < max || c.chat.id === open);
}

/** The key of what is typed in a chat's box: each chat has its own draft, quotes, reply and files. */
export function boxKeyOf(botKey: string, chatId: string | undefined): string {
  return chatId ? `${botKey}#${chatId}` : botKey;
}

/** "63 runs", for a job: how often it ran. Empty for a conversation. */
export function chatRuns(chat: Pick<Chat, "kind" | "runCount">): string {
  if (chat.kind !== ChatKind.JOB || chat.runCount === 0) return "";
  return chat.runCount === 1 ? "1 run" : `${chat.runCount.toLocaleString("en-US")} runs`;
}

/** The app a reported agent's word-for-word chat is in, for the line that says so; undefined for one Semper reads in full. */
export function chatApp(provider: string): string | undefined {
  if (!isReported(provider)) return undefined;
  return CONNECTOR_PLATFORMS[provider]?.app || "its own app";
}

/** Over a reported agent's threads: whose words they are, and where the rest is. */
export function ownAccount(bot: Pick<Bot, "name" | "provider"> & Partial<Pick<Bot, "route">>): string {
  // The person's own bot (DECISIONS 353): one that listens says all it has to say here.
  if (bot.provider === LOCAL_PROVIDER) return bot.route === "listening" ? "" : `This is what ${bot.name} told Semper.`;
  const app = chatApp(bot.provider);
  return app ? `This is ${bot.name}'s own account. The word-for-word chat stays in ${app}.` : "";
}

/** Why the box is not there, for a chat only the agent's own app can write in. */
export function cannotWrite(chat: Pick<Chat, "kind">, bot: Pick<Bot, "name" | "provider">): string {
  return chat.kind === ChatKind.JOB
    ? "This job runs on its schedule, so there is nobody to write to here."
    : `${providerName(bot.provider)} takes messages for this chat only where it started.`;
}

/** What a message from an agent's own page does, for one whose words Semper hands over itself. */
export function newWorkLine(bot: Pick<Bot, "provider">): string | undefined {
  if (bot.provider === SEMPER_PROVIDER) return "Starts a new chat.";
  return isReported(bot.provider) ? undefined : "Goes to its chat with Semper.";
}

/** True while an agent has chats, so its page is a list of them. */
export function hasChats(snap: Pick<GetSnapshotResponse, "chats" | "bots"> | undefined, botKey: string): boolean {
  const chats = chatsOf(snap, botKey);
  return chats.length > 0 && !oneThread(snap?.bots.find((b) => b.botKey === botKey), chats);
}

/**
 * True for a script of the person's own with one job at most (DECISIONS 353,
 * 355): what it asked and what it did then are one story, so its page is that
 * thread, and a list of chats would only be a click in the way.
 */
export function oneThread(bot: Pick<Bot, "provider" | "route"> | undefined, chats: readonly Pick<Chat, "writable" | "kind">[]): boolean {
  return bot !== undefined && chats.filter((c) => c.kind === ChatKind.JOB).length <= 1 && onlyReports(bot, chats);
}
