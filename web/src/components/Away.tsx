// Agents on a platform Semper does not read now (DECISIONS 321): what they
// asked before, as one quiet card in the Inbox, and the line that stands
// where the message box would. Neither ever counts as something that needs you.
import { useId, useState } from "react";
import { Link } from "@tanstack/react-router";
import type { Bot, ProviderStatus } from "../gen/semper/v1/semper_pb";
import { awayWords } from "../lib/agents";
import { asideHoldLine, asideHoldSpoken } from "../lib/aside";
import { isConnectorProvider } from "../lib/connector";
import type { ApartItems } from "../lib/interrupts";
import { useCountdownClock } from "../lib/now";
import { providerName, toDate } from "../lib/proto";
import { useSetAside } from "../lib/setaside";
import { useShell } from "../lib/shell";
import { askPreview } from "../lib/interrupts";
import { dayClock } from "../lib/time";
import { LightShape } from "./Light";

/** When Semper last read a platform, or undefined when it does not say. */
function lastRead(providers: readonly ProviderStatus[], provider: string): Date | undefined {
  return toDate(providers.find((p) => p.provider === provider)?.lastOkAt);
}

function ConnectButton({ provider, className }: { provider: string; className: string }) {
  const shell = useShell();
  return (
    <button type="button" className={className} onClick={() => shell.openSettingsAt("connections", isConnectorProvider(provider) ? provider : undefined)}>
      Connect {providerName(provider)}
    </button>
  );
}

interface AwayItemProps {
  apart: ApartItems;
  providers: readonly ProviderStatus[];
  /** Agent names by key. */
  names: ReadonlyMap<string, string>;
  /** Deadline names by id. */
  duties: ReadonlyMap<string, string>;
  now: Date;
}

/** What waited on one platform when Semper last read it: Connect, Show them, Dismiss them. */
export function AwayItem({ apart, providers, names, duties, now }: AwayItemProps) {
  const { all, start, undo } = useSetAside();
  const [shown, setShown] = useState(false);
  const listId = useId();
  const { provider, items } = apart;
  const app = providerName(provider);
  const ids = new Set(items.map((i) => i.id));
  const mine = all.filter((a) => ids.has(a.interruptId));
  const holding = mine.find((a) => a.phase === "holding");
  const failed = mine.find((a) => a.phase === "failed");
  const clock = useCountdownClock(holding !== undefined);
  const read = lastRead(providers, provider);
  const one = items.length === 1;
  return (
    <li className="inbox-card" data-away={true}>
      <div className="inbox-item">
        <span className="light-slot">
          <LightShape state="quiet" />
        </span>
        <span className="inbox-agent">{app} is not connected</span>
        <span className="inbox-how">
          {one ? "1 thing" : `${items.length} things`} waited for you when Semper last read it{read ? `, ${dayClock(read, now)}` : ""}.{" "}
          {one ? "It may be settled already." : "They may be settled already."}
        </span>
      </div>
      <div className="inbox-ask">
        {holding ? (
          <p className="ask-line">
            <span aria-hidden="true">{asideHoldLine(holding, clock)}</span>
            <span className="sr-only" role="status">
              {asideHoldSpoken(holding)}
            </span>
            <button type="button" className="text-action text-action-strong" onClick={() => mine.forEach((a) => undo(a.interruptId))}>
              Undo
            </button>
          </p>
        ) : (
          <>
            {failed ? (
              <p className="conn-error" role="alert">
                Not dismissed: {failed.error || "Semper did not answer"}
              </p>
            ) : null}
            <div className="ask-foot">
              <ConnectButton provider={provider} className="text-action text-action-strong" />
              <button type="button" className="text-action" aria-expanded={shown} aria-controls={listId} onClick={() => setShown((s) => !s)}>
                {shown ? "Hide" : "Show"} {one ? "it" : "them"}
              </button>
              <button type="button" className="text-action" title="Clear them in Semper. Nothing goes to the agents." onClick={() => items.forEach((i) => start(i, "dismiss"))}>
                Dismiss {one ? "it" : "them"}
              </button>
            </div>
          </>
        )}
        {shown ? (
          <ul className="away-list" id={listId}>
            {items.map((i) => {
              const words = (
                <>
                  <span className="away-who">{names.get(i.botKey) ?? i.botKey}</span> {askPreview(i, duties.get(i.dutyId))}
                </>
              );
              return (
                <li key={i.id}>
                  {i.runId ? (
                    <Link to="/run/$runId" params={{ runId: i.runId }}>
                      {words}
                    </Link>
                  ) : (
                    <Link to="/agent/$botKey" params={{ botKey: i.botKey }}>
                      {words}
                    </Link>
                  )}
                </li>
              );
            })}
          </ul>
        ) : null}
      </div>
    </li>
  );
}

/** Where the message box would be: why there is none, and the way back. */
export function AwayNote({ bot, providers, now }: { bot: Bot; providers: readonly ProviderStatus[]; now: Date }) {
  const read = lastRead(providers, bot.provider);
  return (
    <p className="composer-hint">
      {awayWords(bot)}, so you cannot message {bot.name} from here.{read ? ` Semper last read it ${dayClock(read, now)}.` : ""} <ConnectButton provider={bot.provider} className="text-action" />
    </p>
  );
}
