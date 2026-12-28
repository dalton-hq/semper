// Helpers for the generated protobuf types.
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

/** A timestamp as a Date, or undefined when unset. */
export function toDate(t: Timestamp | undefined): Date | undefined {
  return t ? timestampDate(t) : undefined;
}

/** A timestamp in Unix milliseconds, or undefined when unset. */
export function toMs(t: Timestamp | undefined): number | undefined {
  return t ? timestampDate(t).getTime() : undefined;
}

/** A provider's name: "grokbot-official" is shown as "Grok Bot". */
export function providerName(provider: string): string {
  // Grok Bot's agents, which report to Semper (DECISIONS 175). "grokbot" is old history's word for them.
  if (provider === "grokbot-official" || provider === "grokbot") return "Grok Bot";
  if (provider === "hermes") return "Hermes";
  if (provider === "claude") return "Claude";
  if (provider === "claude-routines") return "Claude Code";
  if (provider === "claude-desktop") return "Claude Desktop";
  // The Semper connector's platforms (DECISIONS 198).
  if (provider === "claude-duet") return "Claude Duet";
  if (provider === "openai-dots") return "OpenAI dots";
  if (provider === "meta-muse") return "Meta Muse";
  if (provider === "rakazo") return "Rakazo";
  if (provider === "mcp-agent") return "MCP agent";
  // A bot Semper runs itself (DECISIONS 339).
  if (provider === "semper") return "Semper";
  // The person's own bot on this computer (DECISIONS 353): a script, a command, any agent.
  if (provider === "local") return "This computer";
  if (provider === "mock") return "Mock provider";
  return provider;
}
