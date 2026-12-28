// Where "Open in <app>" goes for an agent or one of its asks (DECISIONS 032,
// 064). Pure: the screens pass the bot key, its name and the ask's entry.
// Only addresses the providers document are used.
import { OFFICIAL_PROVIDER, deepLink } from "./official";
import { CONNECTOR_PLATFORMS } from "./connector";

export interface Handoff {
  provider: string;
  label: string;
  /** Undefined when Semper has no link: then hint says where to go. */
  href?: string;
  hint?: string;
}

/** Where a person manages their Claude Code routines and their runs (docs/CLAUDE_API.md 6). */
export const CLAUDE_ROUTINES_URL = "https://claude.ai/code/routines";

const SESSION = /^sesn_[A-Za-z0-9]{1,128}$/;
const EVENT = /^sevt_[A-Za-z0-9]{1,128}$/;
const WORKSPACE = /^wrkspc_[A-Za-z0-9]{1,64}$/;

/** The provider id in a bot key: "claude" in "claude:agent_01a"; empty without one. */
export function providerOf(botKey: string): string {
  return botKey.slice(0, Math.max(0, botKey.indexOf(":")));
}

/** The Console workspace a provider's links open in (DECISIONS 103); empty is the Default workspace. */
export function workspaceOf(providers: readonly { provider: string; workspaceId: string }[] | undefined, provider: string): string {
  return providers?.find((p) => p.provider === provider)?.workspaceId ?? "";
}

/**
 * The hand-off for an agent, or for one of its asks when entryId is given:
 * for a Claude Code routine, its page on claude.ai; for
 * a Claude Managed Agents ask, its session in the Console's session viewer,
 * at the event that asks (the Console's documented session address), in the
 * workspace the key belongs to when Semper knows it, else the Default
 * workspace. Hermes Agent has no app to open. An agent that reports to Semper
 * opens with Grok Bot's prompt link, by the id from its share link. Claude
 * Duet opens Duet, an OpenAI dot ChatGPT and Meta Muse Muse (DECISIONS 202, 303).
 * Rakazo runs where the person put it, so it has no address to open (336).
 */
export function handoffFor(botKey: string, botName: string, entryId?: string, workspace?: string, appBotId?: string): Handoff | undefined {
  const provider = providerOf(botKey);
  switch (provider) {
    case OFFICIAL_PROVIDER:
      // Grok Bot's documented prompt link, with no text: it opens the chat (DECISIONS 175).
      return {
        provider,
        label: "Open in Grok Bot",
        href: appBotId ? deepLink(appBotId, "") : undefined,
        hint: `Open the Grok Bot app and go to ${botName}'s chat. Paste its share link in Settings, Grok Bot, to open it from here.`,
      };
    case "claude-duet":
    case "openai-dots":
    case "meta-muse": {
      // The app's own documented address: its approvals stay there (DECISIONS 202).
      const open = CONNECTOR_PLATFORMS[provider]!.open!;
      return { provider, label: open.label, href: open.href };
    }
    case "claude-routines":
      return { provider, label: "Open in Claude", href: CLAUDE_ROUTINES_URL };
    case "claude": {
      const [session, event, ...rest] = (entryId ?? "").split(":");
      if (rest.length > 0 || !session || !event || !SESSION.test(session) || !EVENT.test(event)) return undefined;
      const ws = workspace && WORKSPACE.test(workspace) ? workspace : "default";
      return { provider, label: "Open in Claude", href: `https://platform.claude.com/workspaces/${ws}/sessions/${session}?event=${event}` };
    }
  }
  return undefined;
}
