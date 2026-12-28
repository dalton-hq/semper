import type { Bot } from "../gen/semper/v1/semper_pb";
import { permittedLogo, platformFor } from "../lib/connections";
import { providerName } from "../lib/proto";
import { MonogramTile, ProviderMark } from "./ConnectionLogo";

/** A group shows at most this many makers. */
const MOST = 4;

/** The makers of a group's members, each once: Claude's platforms share one logo, so they count as one. */
function makersOf(members: readonly Bot[]): string[] {
  const seen = new Map<string, string>();
  for (const { provider } of members) {
    const platform = platformFor(provider);
    const look = (platform && permittedLogo(platform)?.src) ?? platform?.id ?? provider;
    if (!seen.has(look)) seen.set(look, provider);
  }
  return [...seen.values()].slice(0, MOST);
}

/**
 * The logo beside a bot's name (DESIGN 8.3.2, DECISIONS 404): its maker's,
 * the same size and place for every maker; Semper's own mark for a bot made
 * in Semper; for a group, the logos of the makers in it. Hidden from screen
 * readers: the name is next to it. Never a state: that is the light.
 */
export function AgentMark({ bot, members = [] }: { bot: Bot; members?: readonly Bot[] }) {
  const inIt = bot.isGroup ? makersOf(members) : [];
  const makers = inIt.length > 0 ? inIt : bot.provider ? [bot.provider] : [];
  if (makers.length === 0) return null;
  return (
    <span className="agent-mark" data-group={bot.isGroup || undefined} data-count={makers.length} aria-hidden="true">
      {makers.map((p) => (platformFor(p) ? <ProviderMark key={p} provider={p} /> : <MonogramTile key={p} letters={providerName(p).charAt(0).toUpperCase()} />))}
    </span>
  );
}
