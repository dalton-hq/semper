// A platform's own group chats (DECISIONS 146): groups of agents with their own
// transcript, not agents. Who wrote what: each member's reply carries its
// author, and the thread names a member once at the start of each turn of
// theirs, with its mark, the way chat apps do. And what a chat is, in words.
// Pure.
import { MessageRole, type Bot, type Message } from "../gen/semper/v1/semper_pb";

/** Who a message is from, by agent when the provider says, else by name; "" for none. */
function authorKey(m: Message): string {
  if (m.authorBotKey) return m.authorBotKey;
  return m.author.trim() ? `name:${m.author.trim()}` : "";
}

/**
 * A message another agent sent this one (DECISIONS 192): the provider gives
 * it as a prompt, like yours, but names the agent that wrote it. Never your bubble.
 */
export function fromAgent(m: Message): boolean {
  return m.role === MessageRole.USER && (m.authorBotKey !== "" || m.author.trim() !== "");
}

/** A member's message the thread shows: a reply with words, or an ask. Notes and empty entries are not. */
function speaks(m: Message): boolean {
  if (m.role === MessageRole.APPROVAL || fromAgent(m)) return true;
  return m.role === MessageRole.BOT && (m.text.trim() !== "" || m.ask !== undefined || m.approval !== undefined);
}

/**
 * The messages of one run that name their author: the first of each turn,
 * where a member starts speaking after another member, after you, or at the
 * start of the run. Notes and empty entries do not break a turn. A chat with
 * one agent has no authors, so it names nobody.
 */
export function authorShown(messages: readonly Message[]): Set<string> {
  const out = new Set<string>();
  let last = "";
  for (const m of messages) {
    if (m.role === MessageRole.USER && !fromAgent(m)) {
      last = "";
      continue;
    }
    if (!speaks(m)) continue;
    const key = authorKey(m);
    if (key && key !== last) out.add(m.entryId);
    last = key;
  }
  return out;
}

export interface Author {
  /** The agent's name in Semper when it lists the agent, else the name the message carries. */
  name: string;
  /** The agent, when Semper lists it (gone ones too, for their mark). */
  bot: Bot | undefined;
  /** The name the message was written under, when the agent has been renamed since; "" otherwise. */
  wroteAs: string;
  /** The name links to the agent's page: Semper lists it and it is still with its provider. */
  linked: boolean;
}

/** Who wrote a message, from the roster; undefined when it names no author. Untrusted text, shown as text. */
export function authorOf(m: Message, roster: readonly Bot[]): Author | undefined {
  const written = m.author.trim();
  if (!written && !m.authorBotKey) return undefined;
  const bot = m.authorBotKey ? roster.find((b) => b.botKey === m.authorBotKey) : undefined;
  const current = bot?.name.trim() ?? "";
  return {
    name: current || written || "A member",
    bot,
    wroteAs: current && written && written !== current ? written : "",
    linked: bot !== undefined && !bot.gone,
  };
}

/** "blog", "blog and social", "blog, social and research". */
export function andList(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

/**
 * What a group chat is, for its Details when the provider gives no
 * description: "A group chat of blog and social." Members Semper does not
 * list are counted, not named.
 */
export function groupChatAbout(members: readonly Bot[], count: number): string {
  const names = members.map((m) => m.name);
  const more = count - names.length;
  if (more > 0) names.push(more === 1 ? "1 more" : `${more} more`);
  return names.length === 0 ? "A group chat." : `A group chat of ${andList(names)}.`;
}
