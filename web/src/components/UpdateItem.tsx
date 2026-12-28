// One update (DECISIONS 149): what changed in a tool or in an agent's setup,
// in a sentence. An agent's update leads with its mark; a tool's with its
// logo, and says whether Semper still works with it, with the tool's own
// light. No light of its own and no needs-you hue: an update is information.
import { Link } from "@tanstack/react-router";
import type { Bot, ProviderStatus, Update } from "../gen/semper/v1/semper_pb";
import { platformFor } from "../lib/connections";
import { membersOf } from "../lib/members";
import { providerName, toDate } from "../lib/proto";
import { ago, clock } from "../lib/time";
import { agentUpdateWords, toolHealth, updateAgentName, versionWords } from "../lib/updates";
import { AgentMark } from "./AgentMark";
import { ConnectionLogo, MonogramTile, ProviderMark } from "./ConnectionLogo";
import { LightShape } from "./Light";

interface Props {
  update: Update;
  /** Every agent Semper knows, for names and marks. */
  bots: readonly Bot[];
  /** Each provider's status: whether Semper still works with a tool. */
  providers?: readonly ProviderStatus[];
  now: Date;
  /** New since the person last looked. */
  isNew?: boolean;
  /** In one agent's Details: its name is above, so the row leaves it out. */
  inAgent?: boolean;
}

/** "18 min ago" within the hour, then the clock: the list's days say which day. */
function when(d: Date | undefined, now: Date, inAgent: boolean): string {
  if (!d) return "";
  if (now.getTime() - d.getTime() < 3_600_000 || inAgent) return ago(d, now);
  return clock(d);
}

function ToolUpdate({ update, providers = [], now, isNew, inAgent = false }: Props) {
  const platform = platformFor(update.provider);
  const words = versionWords(update);
  const status = providers.find((p) => p.provider === update.provider);
  const health = toolHealth(status, now);
  const notes = platform?.releaseNotes;
  const at = toDate(update.at);
  return (
    <li className="upd" data-new={isNew || undefined}>
      <span className="upd-mark">
        {platform ? <ConnectionLogo platform={platform} variant="inline" /> : <MonogramTile letters={providerName(update.provider).charAt(0).toUpperCase()} />}
      </span>
      <div className="upd-main">
        <p className="upd-text">{words.text}</p>
        {words.detail ? <p className="upd-detail">{words.detail}</p> : null}
        <p className="upd-health" data-tone={health.ok ? undefined : "alert"}>
          <span className="light-slot">
            <LightShape state={health.light} />
          </span>
          <span>
            {health.text}
            {health.ok ? null : (
              <>
                {" "}
                <Link to="/settings">Open Settings</Link>
              </>
            )}
          </span>
        </p>
        {notes ? (
          <p className="upd-detail">
            {notes && "href" in notes ? (
              <a href={notes.href} target="_blank" rel="noreferrer">
                {providerName(update.provider)} release notes
              </a>
            ) : notes ? (
              notes.none
            ) : null}
          </p>
        ) : null}
      </div>
      <span className="upd-when num">
        {isNew ? <span className="upd-new">New</span> : null}
        {when(at, now, inAgent)}
      </span>
    </li>
  );
}

function AgentUpdate({ update, bots, now, isNew, inAgent = false }: Props) {
  const bot = bots.find((b) => b.botKey === update.botKey);
  const nameOf = (key: string) => bots.find((b) => b.botKey === key)?.name ?? key.split(":").slice(1).join(":");
  const name = updateAgentName(update, bot);
  const words = agentUpdateWords(update, nameOf);
  const at = toDate(update.at);
  const linked = bot && !bot.gone;
  return (
    <li className="upd" data-new={isNew || undefined} data-compact={inAgent || undefined}>
      {inAgent ? null : (
        <span className="upd-mark">
          {bot ? <AgentMark bot={bot} members={membersOf(bot, bots)} /> : <ProviderMark provider={update.provider} />}
        </span>
      )}
      <div className="upd-main">
        <p className="upd-text">
          {inAgent ? null : linked ? (
            <>
              <Link to="/agent/$botKey" params={{ botKey: update.botKey }} className="upd-agent">
                {name}
              </Link>{" "}
            </>
          ) : (
            <span className="upd-agent">{name} </span>
          )}
          {words.text}
        </p>
        {words.detail ? <p className="upd-detail upd-quote">{words.detail}</p> : null}
      </div>
      <span className="upd-when num">
        {isNew ? <span className="upd-new">New</span> : null}
        {when(at, now, inAgent)}
      </span>
    </li>
  );
}

/** One update: a tool's own, or an agent's. */
export function UpdateItem(props: Props) {
  return props.update.botKey === "" ? <ToolUpdate {...props} /> : <AgentUpdate {...props} />;
}
