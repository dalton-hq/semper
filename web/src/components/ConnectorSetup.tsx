// A connector platform's setup sheet (DECISIONS 198 to 203, 228, 281 to 284,
// 388, DESIGN 7.13), in three steps with one open at a time: this computer's
// address, through the Cloudflare tunnel Semper runs while the Semper relay is
// not live (282), or on the relay (or the person's own Funnel command, or for
// testing an address the person gives); adding Semper in the platform and
// allowing its request with one click (283); then the words that make an agent
// check in for the first time. The daemon says where the way stops, so the
// sheet moves on by itself, and after a minute with nothing new it says where
// to look. For Funnel and the person's own tunnel, Semper shows the command to
// run and runs nothing.
import { useEffect, useId, useState, type ReactNode } from "react";
import { ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";
import type { ConnectorSetup as Setup } from "../gen/semper/v1/semper_pb";
import {
  useConnectionRequests,
  useRanOutRequests,
  useConnectorReach,
  useConnectorSetup,
  useGetCloudflared,
  useRevokeConnection,
  useSetConnectorDoor,
  useSnapshot,
  useSwitchConnector,
} from "../lib/data";
import { addressChangedLine } from "../lib/addressChanges";
import { allowStepLine, firstPageNote, liveRequests, ranOutLine } from "../lib/connectionRequests";
import {
  ADDRESS_LINE,
  CONNECTOR_PLATFORMS,
  FIRST_WORDS,
  NAME_LINE,
  NO_CHECK_IN,
  OTHER_WAYS,
  OWN_ADDRESS,
  OWN_FUNNEL,
  RELAY_LINE,
  SHARED_LINE,
  STUCK_MS,
  TUNNEL_LINE,
  USE_TUNNEL,
  addressCommand,
  askingNote,
  connectorDoor,
  connectorMessage,
  connectorPlace,
  connectorAddLinks,
  connectorSettings,
  connectorSteps,
  nothingAsked,
  relayLight,
  remoteLines,
  runNote,
  stepAt,
  stopAt,
  watchMessage,
  tunnelLight,
  wayBackLine,
  type ConnectorStep,
} from "../lib/connector";
import { useNow } from "../lib/now";
import { LOCAL_PROVIDER } from "../lib/ownBots";
import { toDate } from "../lib/proto";
import { connectionLines, logLight, logWhen, reachLine } from "../lib/reach";
import { useShell } from "../lib/shell";
import type { LightState } from "../lib/lights";
import { ConnectionRequestCard } from "./ConnectionRequest";
import { LightShape } from "./Light";
import { ReachableWhile } from "./OpenAtLogin";
import { CopyButton, Copyable } from "./OfficialSetup";

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

/** A line of words with its light. */
function Line({ light, children }: { light: LightState; children: ReactNode }) {
  return (
    <p className="settings-line" role="status">
      <span className="light-slot">
        <LightShape state={light} />
      </span>
      {children}
    </p>
  );
}

/**
 * One numbered step. The one the person is at is open. One that is done is a
 * lit light and its result, and one to come is its title: either opens on
 * Show. What is folded stays in place, so nothing typed is lost.
 */
function Step({ n, at, step, done, children }: { n: number; at: number; step: ConnectorStep; done: ReactNode; children: ReactNode }) {
  const [shown, setShown] = useState<{ at: number; open: boolean }>();
  const now = n === at;
  // Show is for the step the person was at: moving on folds it again.
  const open = now || (shown?.at === at && shown.open);
  const body = useId();
  return (
    <li className="official-step" aria-label={step.title} data-step={now ? "now" : n < at ? "done" : "next"} aria-current={now ? "step" : undefined}>
      <div className="official-step-head">
        <h5>
          <span className="num">{n + 1}.</span> {step.title}
        </h5>
        {now ? null : (
          <button type="button" className="text-action" aria-expanded={open} aria-controls={body} aria-label={`${open ? "Hide" : "Show"}: ${step.title}`} onClick={() => setShown({ at, open: !open })}>
            {open ? "Hide" : "Show"}
          </button>
        )}
      </div>
      {n < at ? <Line light="ran">{done}</Line> : null}
      <div className="official-step-body" id={body} hidden={!open}>
        {children}
      </div>
    </li>
  );
}

function Status({ ok, children }: { ok: boolean; children: ReactNode }) {
  return <Line light={ok ? "ran" : "failed"}>{children}</Line>;
}

/** How to give Semper an address of your own: point a tunnel at the door, and what the tunnel can read (DECISIONS 281). */
function AddressHow({ st }: { st: Setup }) {
  return (
    <>
      <p className="settings-note">
        Point any https tunnel at Semper's door, port {st.port}, and paste the address it gives you. A Cloudflare quick tunnel needs no account:
      </p>
      <Copyable text={addressCommand(st.port)} />
      <p className="settings-note">{ADDRESS_LINE}</p>
    </>
  );
}

/** The address field and Use this address: the daemon checks it, and says in one sentence what to paste when it cannot use it. */
function AddressForm({ st }: { st: Setup }) {
  const setDoor = useSetConnectorDoor();
  const [value, setValue] = useState(st.address);
  const id = useId();
  return (
    <form
      className="conn-form"
      aria-label="Your own address"
      noValidate
      onSubmit={(e) => {
        e.preventDefault();
        setDoor.mutate({ provider: st.provider, door: "address", address: value });
      }}
    >
      <label className="conn-field" htmlFor={id}>
        The https address your tunnel shows
      </label>
      <input
        id={id}
        className="conn-input"
        type="url"
        inputMode="url"
        autoComplete="off"
        spellCheck={false}
        value={value}
        placeholder="https://your-name.trycloudflare.com"
        onChange={(e) => setValue(e.target.value)}
      />
      <div className="conn-form-actions">
        <button type="submit" className="button" disabled={setDoor.isPending || value.trim() === ""}>
          {setDoor.isPending ? "Switching" : "Use this address"}
        </button>
      </div>
      {setDoor.isError ? (
        <p className="conn-error" role="alert">
          {reason(setDoor.error) || "Semper could not use that address."}
        </p>
      ) : null}
    </form>
  );
}

/** Step 1 with the Semper relay: this computer's address, its light, and the doors to the person's own Funnel or address. */
function Address({ st, url, turnOn, checkDoor }: { st: Setup; url: string; turnOn: ReactNode; checkDoor: ReactNode }) {
  const setDoor = useSetConnectorDoor();
  const light = relayLight(st.relay, st.name);
  const ready = st.relay?.state === "ready";
  // With no domain the relay is not live, so there is no address to reach (DECISIONS 233, 245): its light says so.
  const notLive = st.relay?.state === "degraded" && !st.relay.domain && !st.relay.host;
  return (
    <>
      {notLive ? null : (
        <p className="settings-note">
          Semper gets this computer an address {CONNECTOR_PLATFORMS[st.provider]?.app || "your agent"} can reach, through the Semper relay. No account, nothing to install.
        </p>
      )}
      <p className="settings-note">{RELAY_LINE}</p>
      {turnOn}
      {st.on || notLive ? <Line light={light.light}>{light.words}</Line> : null}
      {st.on && url && st.relay?.host ? <Copyable text={url} label="Copy the address" /> : null}
      {ready ? checkDoor : null}
      <details className="connector-other-door">
        <summary>{OWN_FUNNEL}</summary>
        <p className="settings-note">
          With your own Funnel, platforms reach this computer by its tailnet name, through Tailscale only. You run one command in Terminal: <code>{st.funnelCommand}</code>.
          Your address changes, so add the connector again with the new one.
        </p>
        <button type="button" className="text-action" disabled={setDoor.isPending} onClick={() => setDoor.mutate({ provider: st.provider, door: "funnel" })}>
          {setDoor.isPending ? "Switching" : "Use my own Funnel"}
        </button>
      </details>
      <details className="connector-other-door">
        <summary>{OWN_ADDRESS}</summary>
        <AddressHow st={st} />
        <AddressForm st={st} />
      </details>
      {st.tunnel ? (
        <details className="connector-other-door">
          <summary>{USE_TUNNEL}</summary>
          <p className="settings-note">
            Semper runs Cloudflare's free tunnel program, cloudflared, and gives you its address. No account. {TUNNEL_LINE} The address changes if the tunnel
            stops, and Semper says so.
          </p>
          <button type="button" className="text-action" disabled={setDoor.isPending} onClick={() => setDoor.mutate({ provider: st.provider, door: "tunnel" })}>
            {setDoor.isPending ? "Switching" : "Use a Cloudflare tunnel"}
          </button>
        </details>
      ) : null}
      {setDoor.isError ? (
        <p className="conn-error" role="alert">
          {reason(setDoor.error) || "Semper could not change the door."}
        </p>
      ) : null}
    </>
  );
}

/**
 * Step 1 with Semper's own Cloudflare tunnel (DECISIONS 282): its light, the
 * connector's address with Copy, and what Cloudflare can read. Nothing to type. The other doors wait under one quiet disclosure.
 */
function Tunnel({ st, url, turnOn, checkDoor }: { st: Setup; url: string; turnOn: ReactNode; checkDoor: ReactNode }) {
  const get = useGetCloudflared();
  const setDoor = useSetConnectorDoor();
  const now = useNow();
  const light = tunnelLight(st.tunnel, st.name, now);
  const state = st.tunnel?.state ?? "off";
  // When the address changed, said beside the new one (DECISIONS 287).
  const changedAt = state === "changed" ? toDate(st.tunnel?.changedAt) : undefined;
  const words = changedAt ? addressChangedLine(st.provider, changedAt, now) : light.words;
  // A tunnel that is reconnecting keeps its address (DECISIONS 285).
  const has = (state === "ready" || state === "changed" || state === "reconnecting") && url !== "";
  return (
    <>
      <p className="settings-note">
        Semper gets this computer an address {CONNECTOR_PLATFORMS[st.provider]?.app || "your agent"} can reach, through a Cloudflare tunnel it runs. No account. {TUNNEL_LINE}
      </p>
      {turnOn}
      {st.on ? <Line light={light.light}>{words}</Line> : null}
      {state === "missing" ? (
        <p className="settings-line">
          <button type="button" className="button" disabled={get.isPending} onClick={() => get.mutate(st.provider)}>
            {get.isPending ? "Getting cloudflared" : "Get cloudflared"}
          </button>
        </p>
      ) : null}
      {get.isError ? (
        <p className="conn-error" role="alert">
          {reason(get.error) || "Semper could not get cloudflared."}
        </p>
      ) : null}
      {has ? <Copyable text={url} label="Copy the address" /> : null}
      {has ? checkDoor : null}
      <details className="connector-other-door">
        <summary>{OTHER_WAYS}</summary>
        {st.relay ? (
          st.tunnel?.leads ? (
            <p className="settings-note">The Semper relay is not live yet. Once it is, it carries your address, passes the encrypted bytes on and does not read them.</p>
          ) : (
            <p className="settings-line">
              <button type="button" className="text-action" disabled={setDoor.isPending} onClick={() => setDoor.mutate({ provider: st.provider, door: "relay" })}>
                {setDoor.isPending ? "Switching" : "Use the Semper relay instead"}
              </button>
            </p>
          )
        ) : null}
        <p className="settings-note">
          With your own Funnel, platforms reach this computer by its tailnet name, through Tailscale only. You run one command in Terminal: <code>{st.funnelCommand}</code>.
        </p>
        <p className="settings-line">
          <button type="button" className="text-action" disabled={setDoor.isPending} onClick={() => setDoor.mutate({ provider: st.provider, door: "funnel" })}>
            {setDoor.isPending ? "Switching" : "Use my own Funnel"}
          </button>
        </p>
        <AddressHow st={st} />
        <AddressForm st={st} />
      </details>
      {setDoor.isError ? (
        <p className="conn-error" role="alert">
          {reason(setDoor.error) || "Semper could not change the door."}
        </p>
      ) : null}
    </>
  );
}

/**
 * The way back from the person's own Funnel or address: Semper's tunnel while
 * the relay is not live (DECISIONS 282), else the Semper relay, when this
 * Semper offers it. From an address with neither, the person's own Funnel.
 */
function BackToRelay({ st }: { st: Setup }) {
  const setDoor = useSetConnectorDoor();
  const door = st.tunnel?.leads ? "tunnel" : st.relay ? "relay" : connectorDoor(st) === "address" ? "funnel" : undefined;
  if (!door) return null;
  const label = door === "tunnel" ? USE_TUNNEL : door === "relay" ? "Use the Semper relay instead" : "Use my own Funnel instead";
  return (
    <>
      <p className="settings-line">
        <button type="button" className="text-action" disabled={setDoor.isPending} onClick={() => setDoor.mutate({ provider: st.provider, door })}>
          {setDoor.isPending ? "Switching" : label}
        </button>
      </p>
      {setDoor.isError ? (
        <p className="conn-error" role="alert">
          {reason(setDoor.error) || "Semper could not change the door."}
        </p>
      ) : null}
    </>
  );
}

/**
 * Step 2: the platform's request to connect while one waits, with Allow and
 * Deny (DECISIONS 283) and nothing beside it. Else how to add Semper there,
 * what Semper waits for, as the daemon says it, and after a minute where to look.
 */
function Add({ st, url, stuck, checked }: { st: Setup; url: string; stuck: boolean; checked: ReactNode }) {
  const now = useNow();
  const firstPage = firstPageNote(st.connectorUrl);
  const waiting = liveRequests(useConnectionRequests(), now).filter((r) => r.provider === st.provider);
  const ranOut = useRanOutRequests().find((r) => r.provider === st.provider && !r.platformOff);
  if (waiting.length > 0) return waiting.map((r) => <ConnectionRequestCard key={r.provider} r={r} now={now} />);
  if (!st.on || !url) return <p className="settings-note">This opens once your address is ready.</p>;
  const at = stopAt(st);
  return (
    <>
      <AddConnector provider={st.provider} url={url} />
      <p className="settings-note">{allowStepLine(st.provider)}</p>
      {firstPage ? <p className="settings-note">{firstPage}</p> : null}
      {at === "add" ? <Line light="needs">{ranOut ? ranOutLine(ranOut, now) : st.stop?.words || "Nothing has asked to connect yet."}</Line> : null}
      {at === "add" && stuck ? (
        <div className="official-stuck" role="status">
          <p className="settings-note">Nothing after a minute? {nothingAsked(st.provider)}</p>
          {checked}
        </div>
      ) : null}
    </>
  );
}

/** Under the steps: whether its agents can reach Semper, then the connections the person allowed, each with Revoke. */
function Connections({ st }: { st: Setup }) {
  const revoke = useRevokeConnection();
  const now = useNow();
  const [askAll, setAskAll] = useState(false);
  const reach = reachLine(
    useConnectorReach().find((r) => r.provider === st.provider),
    now,
  );
  // Before the first connection the steps say what is missing, and this would say it again.
  if (st.connections.length === 0 && st.agents.length === 0) return null;
  return (
    <div className="official-connections">
      {reach && st.on && st.agents.length > 0 ? (
        <Line light={reach.light}>{reach.text}</Line>
      ) : null}
      {st.connections.length > 0 ? (
        <ul className="official-agents" aria-label="Connections">
          {st.connections.map((c) => {
            // When each was made tells two from the same client apart (DECISIONS 299).
            const lines = connectionLines(c, st.provider, now);
            return (
              <li key={c.id} className="official-agent">
                <span>
                  {c.clientName || "A client"}, back to {c.redirectHost}
                </span>
                <span className="conn-meta">
                  {lines.made} {lines.used}
                </span>
                {lines.unused ? (
                  <p className="settings-line" role="status">
                    <span className="light-slot">
                      <LightShape state="needs" />
                    </span>
                    {lines.unused}
                  </p>
                ) : null}
                <button
                  type="button"
                  className="text-action"
                  disabled={revoke.isPending}
                  onClick={() => revoke.mutate({ provider: st.provider, connectionId: c.id })}
                >
                  Revoke
                </button>
              </li>
            );
          })}
        </ul>
      ) : null}
      {st.connections.length > 1 ? (
        askAll ? (
          <p className="settings-line">
            Revoke every connection of {st.name}? Its agents stop reaching Semper until you allow one again.
            <button
              type="button"
              className="text-action text-action-strong"
              disabled={revoke.isPending}
              onClick={() => revoke.mutate({ provider: st.provider }, { onSuccess: () => setAskAll(false) })}
            >
              Revoke all
            </button>
            <button type="button" className="text-action" onClick={() => setAskAll(false)}>
              Keep them
            </button>
          </p>
        ) : (
          <button type="button" className="text-action" onClick={() => setAskAll(true)}>
            Revoke all
          </button>
        )
      ) : null}
      {revoke.isError ? (
        <p className="conn-error" role="alert">
          {reason(revoke.error) || "Semper could not revoke it."}
        </p>
      ) : null}
    </div>
  );
}

/**
 * The platform's connection log (DECISIONS 299), under a quiet disclosure:
 * requests to connect and how they ended, connections made and revoked,
 * address changes, connections left on an old address, and the calls Semper
 * refused, newest first. Never a token, a code or a match word.
 */
function ConnectionLog({ st }: { st: Setup }) {
  const now = useNow();
  if (st.log.length === 0) return null;
  return (
    <details className="connector-other-door receipts-skill">
      <summary>Connection log</summary>
      <ul className="official-agents" aria-label={`${st.name} connection log`}>
        {st.log.map((e) => (
          <li key={`${e.door ? "door" : "own"}-${e.id}`} className="official-agent">
            <span className="settings-line">
              <span className="light-slot">
                <LightShape state={logLight(e)} />
              </span>
              {e.words}
            </span>
            <span className="conn-meta num">{logWhen(e, now)}</span>
          </li>
        ))}
      </ul>
    </details>
  );
}

/** Who reports, once one does: step 3's lit line, with a way to the newest. */
function Reports({ st, onLeave }: { st: Setup; onLeave: () => void }) {
  const bots = (useSnapshot().data?.bots ?? []).filter((b) => b.provider === st.provider && !b.gone);
  const newest = [...bots].sort((a, b) => (toDate(b.lastActivityAt)?.getTime() ?? 0) - (toDate(a.lastActivityAt)?.getTime() ?? 0))[0];
  return (
    <>
      {st.agents.length === 1 ? "1 agent reports to Semper. It is in the sidebar." : `${st.agents.length} agents report to Semper. They are in the sidebar.`}{" "}
      {newest ? (
        <Link to="/agent/$botKey" params={{ botKey: newest.botKey }} className="text-action text-action-strong" onClick={onLeave}>
          Open {newest.name}
        </Link>
      ) : null}
    </>
  );
}

/** Whether Semper can wake each dot, or why not. */
function Wakes({ st }: { st: Setup }) {
  if (st.wayBack !== "events" || st.agents.length === 0) return null;
  return (
    <ul className="official-agents">
      {st.agents.map((a) => (
        <li key={a.key} className="official-agent">
          <span>{a.key}</span>
          <span className="conn-meta">
            {a.wakeProblem || (a.subscribed ? "Semper can wake it." : "Not subscribed to Semper's event: your words wait until it checks in.")}
          </span>
        </li>
      ))}
    </ul>
  );
}

function Out({ href, primary = false, children }: { href: string; primary?: boolean; children: ReactNode }) {
  return (
    <a className={primary ? "button button-primary" : "text-action"} href={href} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

/** A message to send an agent, whole, with Copy. */
function Message({ text }: { text: string }) {
  return (
    <>
      <pre className="connector-message">
        <code>{text}</code>
      </pre>
      <CopyButton text={text} label="Copy the message" />
    </>
  );
}

/**
 * How step 2 starts: the shortest way each platform documents to take the
 * address. Claude's window opens filled in (DECISIONS 329). Muse and Rakazo
 * take one message in the chat, which goes on to the first check-in (303,
 * 389). ChatGPT has a page and a form (389). A coding agent on another
 * computer has one command.
 */
function AddConnector({ provider, url }: { provider: string; url: string }) {
  const app = CONNECTOR_PLATFORMS[provider]?.app;
  const message = connectorMessage(provider, url);
  const place = connectorPlace(provider);
  if (message) {
    return (
      <>
        <p className="settings-note">Send {provider === "rakazo" ? "your bot in Rakazo" : app} this message. It connects itself, starts the sign-in, then says hello. No key to paste.</p>
        <Message text={message} />
        {place ? (
          <details className="connector-other-door">
            <summary>Or fill in Rakazo's form yourself</summary>
            <p className="settings-note">
              {place.where} Name it Semper and give it this address. {place.then}
            </p>
            <Copyable text={url} />
            <p className="settings-note">{place.self}</p>
          </details>
        ) : null}
      </>
    );
  }
  const where = connectorSettings(provider);
  const add = connectorAddLinks(provider, url);
  if (add) {
    return (
      <>
        <p className="settings-note">Claude opens with Semper filled in. Click Continue, then Add, then Connect beside Semper in the list.</p>
        <p className="settings-line">
          <Out href={add.own.href} primary>
            {add.own.label}
          </Out>
          {where ? <Out href={where.href}>{where.label}</Out> : null}
        </p>
        <details className="connector-other-door">
          <summary>On a Team or Enterprise plan</summary>
          <p className="settings-note">An owner adds it once. Everyone there sees the connector and its address, but no one gets in without your Allow.</p>
          <Out href={add.team.href}>{add.team.label}</Out>
        </details>
        <details className="connector-other-door">
          <summary>Paste the address yourself</summary>
          <Copyable text={url} />
        </details>
      </>
    );
  }
  if (provider === "openai-dots" && where) {
    return (
      <>
        <p className="settings-note">
          Open ChatGPT's plugins, choose the plus, then Add custom MCP server. Name it Semper, paste this address and pick OAuth. Choose I understand and want to
          continue, then Create as a plugin. Then install it from your own plugins, so your dots can use it.
        </p>
        <Copyable text={url} label="Copy the address" />
        <p className="settings-line">
          <Out href={where.href} primary>
            {where.label}
          </Out>
          <Out href={`${where.href}?view=personal`}>Open your own plugins</Out>
        </p>
      </>
    );
  }
  return (
    <>
      <p className="settings-note">Give your agent this address as a remote MCP server named Semper. It signs in with OAuth: no key to paste.</p>
      <Copyable text={url} label="Copy the address" />
      <details className="connector-other-door">
        <summary>Claude Code or Codex on another computer</summary>
        {remoteLines(url).map((l) => (
          <div key={l.id} className="own-way">
            <p className="settings-note">{l.label}, in the terminal there:</p>
            <Copyable text={l.line} />
          </div>
        ))}
      </details>
    </>
  );
}

/** Step 3: what to send an agent, and what Semper heard. After a minute, the platforms' own question before a tool, and the text to paste. */
function Hello({ st, stuck }: { st: Setup; stuck: boolean }) {
  const at = stopAt(st);
  const app = CONNECTOR_PLATFORMS[st.provider]?.app;
  const itself = connectorMessage(st.provider, st.connectorUrl) !== undefined;
  const asking = askingNote(st.provider);
  const note = runNote(st.provider);
  const watch = watchMessage(st.provider);
  return (
    <>
      <p className="settings-note">{itself ? "It goes on by itself. If it stops after the sign-in, or for another agent, send this:" : `Send this to your agent${app ? ` in ${app}` : ""}:`}</p>
      <Copyable text={FIRST_WORDS} />
      {note ? <p className="settings-note">{note}</p> : null}
      {at === "refused" ? <Line light="failed">{st.stop?.words}</Line> : null}
      {at === "checkin" ? <Line light="working">{stuck && st.stop ? st.stop.words : "Waiting for the first check-in..."}</Line> : null}
      <p className="settings-note">
        {NAME_LINE} {wayBackLine(st)}
      </p>
      {asking ? (
        <details className="connector-other-door">
          <summary>{asking.title}</summary>
          <p className="settings-note">{asking.text}</p>
        </details>
      ) : null}
      {watch ? (
        <details className="connector-other-door">
          <summary>Have another bot start when you write to it</summary>
          <p className="settings-note">
            Send it this once in {app}. It then asks Semper every 5 minutes whether something waits: Semper says yes or no, never your words.
          </p>
          <Message text={watch} />
        </details>
      ) : null}
      <details className="connector-other-door receipts-skill" open={stuck && at === "checkin" ? true : undefined}>
        <summary>{NO_CHECK_IN}</summary>
        <p className="settings-note">
          Some platforms do not pass Semper's instructions on to the agent. Paste this into its instructions: the same text works for every agent.
        </p>
        <p className="settings-note">
          A deadline that counts reports still needs your words: add a line like "blog-daily is the daily post." to the agent's instructions.
        </p>
        <pre>
          <code>{st.instructions}</code>
        </pre>
        <CopyButton text={st.instructions} label="Copy the instructions" />
      </details>
    </>
  );
}

/** True once a step has been open for a minute with nothing new. */
function useStuck(at: string): boolean {
  const [late, setLate] = useState<string>();
  useEffect(() => {
    const t = window.setTimeout(() => setLate(at), STUCK_MS);
    return () => window.clearTimeout(t);
  }, [at]);
  return late === at;
}

/** The sheet under a connector platform's row. */
export function ConnectorSetup({ provider, onClose }: { provider: string; onClose: () => void }) {
  const base = useConnectorSetup(provider);
  const shell = useShell();
  const now = useNow();
  const called = useRanOutRequests().find((r) => r.provider === provider && r.platformOff);
  const [look, setLook] = useState(false);
  const [door, setDoor] = useState(false);
  const looked = useConnectorSetup(provider, true, false, look);
  const checked = useConnectorSetup(provider, false, true, door);
  const toggle = useSwitchConnector();
  const [askOff, setAskOff] = useState(false);
  const st = base.data;
  const at = st ? stopAt(st) : "off";
  const stuck = useStuck(at);
  // Nothing asked for a minute: Semper looks once whether its own address answers, so the person does not have to wonder.
  useEffect(() => {
    if (stuck && at === "add") setDoor(true);
  }, [stuck, at]);
  if (base.isPending) return <p className="settings-note">Reading the connector.</p>;
  if (!st) return <p className="field-error">Semper could not read the connector: {reason(base.error) || "no answer"}.</p>;
  if (!st.available) return <p className="settings-note">{st.whyNot}</p>;
  const p = CONNECTOR_PLATFORMS[provider];
  const way = connectorDoor(st);
  const steps = connectorSteps(p ?? { provider, name: st.name, app: "", path: "/mcp" }, way);
  const funnel = look ? looked.data?.funnel : undefined;
  const url = way === "funnel" ? looked.data?.connectorUrl || checked.data?.connectorUrl || st.connectorUrl : st.connectorUrl;
  const doorCheck = (door ? checked.data?.door : undefined) ?? st.door;
  const checkButton = (
    <button type="button" className="text-action" disabled={!st.on || checked.isFetching} onClick={() => (door ? void checked.refetch() : setDoor(true))}>
      {checked.isFetching ? "Checking" : "Check the door"}
    </button>
  );
  const checkDoor = (
    <>
      <p className="settings-line">{checkButton}</p>
      {doorCheck ? <Status ok={doorCheck.ok}>{doorCheck.words}</Status> : null}
    </>
  );
  const turnOn = st.on ? null : (
    <>
      <p className="settings-line">
        <button type="button" className="button button-primary" disabled={toggle.isPending} onClick={() => toggle.mutate({ provider, on: true })}>
          {toggle.isPending ? "Turning on" : `Turn on ${st.name}`}
        </button>
      </p>
      {called ? <p className="settings-note">{ranOutLine(called, now)}</p> : null}
    </>
  );
  const step = stepAt(at);
  // An address that needs no name of its own is given where it is asked for, so a done step only says it is ready.
  const host = url.startsWith("https://") && !url.includes("<") ? new URL(url).hostname : "";
  return (
    <section className="official-setup" aria-label={`${st.name} setup`}>
      <p className="settings-note">
        Its agents report here, and ask you here: a question, or your approval before they act.{p?.app ? ` ${p.app}'s own approval cards stay in ${p.app}.` : ""}
      </p>
      {provider === "mcp-agent" ? (
        <p className="settings-line">
          Does it run on this computer? Then it needs no address and no sign-in.
          <button type="button" className="text-action text-action-strong" onClick={() => shell.openSettingsAt("connections", LOCAL_PROVIDER)}>
            Connect it with one line
          </button>
        </p>
      ) : null}
      {toggle.isError ? (
        <p className="conn-error" role="alert">
          {reason(toggle.error) || "Semper could not change it."}
        </p>
      ) : null}
      {st.listenError ? <Status ok={false}>{st.listenError}</Status> : null}
      {at === "switched_off" ? <Status ok={false}>{st.stop?.words}</Status> : null}
      <ol className="official-steps">
        <Step n={0} at={step} step={steps[0]!} done={host ? `Your address is ready: ${host}` : "Your address is ready."}>
          {way === "relay" ? (
            <Address st={st} url={url} turnOn={turnOn} checkDoor={checkDoor} />
          ) : way === "tunnel" ? (
            <Tunnel st={st} url={url} turnOn={turnOn} checkDoor={checkDoor} />
          ) : way === "address" ? (
            <>
              {turnOn}
              <p className="settings-note">
                {p?.app || "The platform"} reaches this computer through a tunnel you run, at the address you give Semper. The app on its own port stays private.
              </p>
              <AddressHow st={st} />
              <AddressForm key={st.address} st={st} />
              <p className="settings-note">If the address changes, paste the new one here, then add the connector again with it.</p>
              <p className="settings-note">{SHARED_LINE}</p>
              {checkDoor}
              <BackToRelay st={st} />
            </>
          ) : (
            <>
              {turnOn}
              <p className="settings-note">
                {p?.app || "The platform"} reaches this Mac through your own Tailscale Funnel, on Semper's door only, port {st.port}. The app on its own port stays private.
                Semper runs nothing for you: run this in Terminal.
              </p>
              <Copyable text={st.funnelCommand} />
              {funnel ? <Status ok={!funnel.problem}>{funnel.problem || `Funnel carries Semper's door, as ${funnel.dnsName}.`}</Status> : null}
              <p className="settings-line">
                <button type="button" className="text-action" disabled={looked.isFetching} onClick={() => (look ? void looked.refetch() : setLook(true))}>
                  {looked.isFetching ? "Looking" : look ? "Look again" : "Look at Funnel"}
                </button>
                {checkButton}
              </p>
              {doorCheck ? <Status ok={doorCheck.ok}>{doorCheck.words}</Status> : null}
              <p className="settings-note">
                To close the door later: <code>{st.funnelOffCommand}</code>. {SHARED_LINE}
              </p>
              <BackToRelay st={st} />
            </>
          )}
        </Step>
        <Step n={1} at={step} step={steps[1]!} done={st.connections.length === 1 ? "Connected. You allowed it here." : `${st.connections.length} connections, allowed by you.`}>
          <Add
            st={st}
            url={url}
            stuck={stuck}
            checked={doorCheck ? <Status ok={doorCheck.ok}>{doorCheck.words}</Status> : checked.isFetching ? <Line light="working">Checking your address...</Line> : null}
          />
        </Step>
        <Step n={2} at={step} step={steps[2]!} done={<Reports st={st} onLeave={() => shell.setSettingsOpen(false)} />}>
          <Hello st={st} stuck={stuck} />
        </Step>
      </ol>
      <ReachableWhile />
      <Wakes st={st} />
      <Connections st={st} />
      <ConnectionLog st={st} />
      <div className="conn-form-actions">
        <button type="button" className="button button-quiet" onClick={onClose}>
          Close the setup
        </button>
        {st.on ? (
          askOff ? (
            <span className="settings-line">
              Turn {st.name} off? Its agents can no longer reach Semper, and every connection is revoked. Their history stays.
              <button
                type="button"
                className="text-action text-action-strong"
                disabled={toggle.isPending}
                onClick={() => toggle.mutate({ provider, on: false }, { onSuccess: () => setAskOff(false) })}
              >
                Turn it off
              </button>
              <button type="button" className="text-action" onClick={() => setAskOff(false)}>
                Keep it on
              </button>
            </span>
          ) : (
            <button type="button" className="text-action" onClick={() => setAskOff(true)}>
              Turn off {st.name}
            </button>
          )
        ) : null}
      </div>
    </section>
  );
}
