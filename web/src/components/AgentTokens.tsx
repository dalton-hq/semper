import type { Bot } from "../gen/semper/v1/semper_pb";
import { useAgentTokens } from "../lib/data";
import { providerName } from "../lib/proto";
import { agentTokenWords } from "../lib/work";

/**
 * In Details' facts: the tokens the agent's runs reported over the last 7
 * and 30 days (DECISIONS 217). Nothing when its provider reported none.
 */
export function AgentTokens({ bot }: { bot: Bot }) {
  const res = useAgentTokens(bot.botKey);
  const words = res.data ? agentTokenWords(res.data) : "";
  if (!words) return null;
  const why = `What its runs' model requests counted, as ${providerName(bot.provider)} reported them. A run that reported nothing is not counted.`;
  return (
    <li className="fact" title={why}>
      <span className="fact-term">Tokens</span>
      <span className="fact-value">
        {words}
        <span className="sr-only">. {why}</span>
      </span>
    </li>
  );
}
