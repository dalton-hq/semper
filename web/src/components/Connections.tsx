// The rows of Settings, Connections (DESIGN 7.5), also shown on the first run
// when nothing is connected yet (DESIGN 7.2): one row per platform, the same
// for every provider, with its status, its light and what to click.
import { createContext, useContext, useEffect, useId, useRef, useState, type FormEvent, type ReactNode, type RefObject } from "react";
import { ConnectError } from "@connectrpc/connect";
import type { ProviderStatus } from "../gen/semper/v1/semper_pb";
import {
  HERMES_ADDRESS_HINT,
  HERMES_DEFAULT_URL,
  PLATFORMS,
  comesFirst,
  offered,
  foldPlatforms,
  platformInUse,
  claudeConnection,
  claudeMeta,
  desktopConnection,
  desktopMeta,
  officialConnection,
  hermesConnection,
  hermesMeta,
  plannedConnection,
  routinesConnection,
  routinesMeta,
  stopLines,
  type ConnectionView,
  type Platform,
} from "../lib/connections";
import {
  useAllowProviderAgain,
  useConnectProvider,
  useConnectorSetup,
  useConnectorsOn,
  useDisconnectProvider,
  useIsDemo,
  useOfficialSetup,
  useProviderStatus,
  useRetryProvider,
  useServerInfo,
  useSnapshot,
  useConnectorReach,
} from "../lib/data";
import { reachLine } from "../lib/reach";
import { LIMITS_NOTE, OFFICIAL_PROVIDER } from "../lib/official";
import { OfficialSetup } from "./OfficialSetup";
import { ConnectorSetup } from "./ConnectorSetup";
import { MoreToggle, foldedId } from "./MorePlatforms";
import { ConnectOwnBot } from "./OwnBots";
import { connectorConnection, isConnectorProvider } from "../lib/connector";
import { LOCAL_PROVIDER, ownConnection } from "../lib/ownBots";
import { useShell, type SetupAsk } from "../lib/shell";
import { useNow } from "../lib/now";
import { AllowAgainDialog } from "./AllowAgainDialog";
import { ConnectionLogo } from "./ConnectionLogo";
import { LightShape } from "./Light";
import { ToolVersion } from "./ToolVersion";

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

/** Opens Settings, Usage at a provider (DECISIONS 183). Settings sets it; the first run does not. */
const OpenUsage = createContext<((provider: string) => void) | undefined>(undefined);

/** The connector platform whose setup sheet opens with Connections, when something asked for one. */
const OpenSetup = createContext<SetupAsk | undefined>(undefined);

/** Whether a row's sheet is open: from the start when something asked for it, and again each time something asks while Settings is open. */
function useSheet(provider: string): [open: boolean, setOpen: (open: boolean) => void, row: RefObject<HTMLDivElement | null>] {
  const ask = useContext(OpenSetup);
  const mine = ask?.provider === provider;
  const [open, setOpen] = useState(mine);
  const [seen, setSeen] = useState(ask);
  if (seen !== ask) {
    setSeen(ask);
    if (mine) setOpen(true);
  }
  const row = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (mine) row.current?.closest("li")?.scrollIntoView?.({ block: "start" });
  }, [ask, mine]);
  return [open, setOpen, row];
}

/** Where a row sits: under a closed More platforms fold it is hidden, with its id there (DECISIONS 280). */
interface FoldPlace {
  hidden: boolean;
  id?: string;
}
const SHOWN: FoldPlace = { hidden: false };
const Fold = createContext<FoldPlace>(SHOWN);

/** A row's stops (DECISIONS 180): each kind of call the provider refused, with the confirm to turn it back on. */
function Stops({ status, allowing, onAllow, onClose }: {
  status: ProviderStatus;
  /** The stop the person asked to turn back on (ProviderStop.scope). */
  allowing: string | undefined;
  onAllow: (scope: string) => void;
  onClose: () => void;
}) {
  const allow = useAllowProviderAgain();
  const what = status.stops.find((s) => s.scope === allowing)?.what || (allowing === "all" ? "calls" : (allowing ?? ""));
  return (
    <>
      {stopLines(status).map((s) => (
        <div key={s.scope} className="conn-stop">
          <p className="conn-state">
            <span className="light-slot">
              <LightShape state="failed" />
            </span>
            <span className="conn-line">{s.text}</span>
          </p>
          {s.detail ? <p className="conn-meta">{s.detail}</p> : null}
          {s.canAllowAgain ? (
            <button type="button" className="text-action" onClick={() => onAllow(s.scope)}>
              Turn back on
            </button>
          ) : null}
        </div>
      ))}
      {allowing ? (
        <AllowAgainDialog
          provider={status.provider}
          what={what}
          busy={allow.isPending}
          error={allow.isError ? `Semper could not turn it back on: ${reason(allow.error) || "no answer"}.` : undefined}
          onClose={onClose}
          onConfirm={() => allow.mutate({ provider: status.provider, scope: allowing }, { onSuccess: onClose })}
        />
      ) : null}
    </>
  );
}

function Row({ platform, view, status, meta, onAction, busy, error, hideAction = false, usage, children }: {
  platform: Platform;
  /** What the daemon says about it: the row shows what the provider refused, with the way to turn it back on. */
  status?: ProviderStatus;
  view: ConnectionView;
  meta?: string;
  /** The provider, when it is connected: Usage says what Semper calls on it. */
  usage?: string;
  onAction?: () => void;
  busy?: string;
  error?: string;
  /** While a form under the row is open, its own buttons act instead. */
  hideAction?: boolean;
  children?: ReactNode;
}) {
  const statusId = useId();
  const openUsage = useContext(OpenUsage);
  const fold = useContext(Fold);
  const [allowing, setAllowing] = useState<string | undefined>();
  return (
    <li className="conn" aria-label={platform.name} id={fold.id} hidden={fold.hidden}>
      <ConnectionLogo platform={platform} />
      <div className="conn-main">
        <p className="conn-name">{platform.name}</p>
        <p className="conn-status" id={statusId}>
          <span className="conn-state">
            <span className="light-slot">
              <LightShape state={view.light} />
            </span>
            {view.state}
          </span>
          {view.line ? <span className="conn-line">{view.line}</span> : null}
        </p>
        {view.detail ? <p className="conn-meta">{view.detail}</p> : null}
        {meta ? <p className="conn-meta num">{meta}</p> : null}
        <ToolVersion provider={platform.provider} />
        {usage && openUsage ? (
          <p className="conn-usage">
            <button type="button" className="text-action" onClick={() => openUsage(usage)}>
              What Semper calls
            </button>
          </p>
        ) : null}
        {error ? (
          <p className="conn-error" role="alert">
            {error}
          </p>
        ) : null}
        {status ? <Stops key={allowing ?? ""} status={status} allowing={allowing} onAllow={setAllowing} onClose={() => setAllowing(undefined)} /> : null}
        {children}
      </div>
      {hideAction || view.action.kind === "none" ? null : (
        <button
          type="button"
          className="button"
          disabled={view.action.disabled || busy !== undefined}
          aria-describedby={statusId}
          onClick={() => (view.action.kind === "allow" ? setAllowing(view.action.scope ?? "all") : onAction?.())}
        >
          {busy ?? view.action.label}
        </button>
      )}
    </li>
  );
}

/** Whether this Semper runs in lab mode: its stand-ins say they are the lab's (DECISIONS 274). */
function useLab(): boolean {
  return Boolean(useServerInfo().data?.lab);
}

/**
 * Hermes Agent (docs/HERMES_API.md): it runs on this computer or on another
 * machine over https (DECISIONS 109), so Connect asks for its address and API
 * key. The daemon checks the address. The key goes to the daemon once and is
 * kept in the keychain; this form forgets it as soon as Semper has it.
 */
function HermesRow({ platform, status, now }: { platform: Platform; status: ProviderStatus | undefined; now: Date }) {
  const lab = useLab();
  const connect = useConnectProvider();
  const disconnect = useDisconnectProvider();
  const retry = useRetryProvider();
  const [open, setOpen] = useState(false);
  const [address, setAddress] = useState(status?.address || HERMES_DEFAULT_URL);
  const [key, setKey] = useState("");
  const addressId = useId();
  const keyId = useId();
  const view = hermesConnection(status, now);
  const connected = Boolean(status?.credentialSource);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!key) return;
    connect.mutate(
      { provider: "hermes", baseUrl: address.trim(), apiKey: key },
      {
        onSuccess: () => {
          setKey("");
          setOpen(false);
        },
      },
    );
  };
  const failed = retry.isError
    ? `Semper could not try again: ${reason(retry.error) || "no answer"}.`
    : disconnect.isError
      ? `Semper could not disconnect Hermes: ${reason(disconnect.error) || "no answer"}.`
      : undefined;

  return (
    <Row
      platform={platform}
      status={status}
      usage={status?.credentialSource ? platform.provider : undefined}
      view={view}
      meta={connected && status ? hermesMeta(status, lab) : undefined}
      busy={retry.isPending ? "Checking" : undefined}
      error={failed}
      hideAction={open}
      onAction={() => (view.action.kind === "connect" ? setOpen(true) : retry.mutate("hermes"))}
    >
      {open ? (
        <form className="conn-form" aria-label="Connect Hermes Agent" onSubmit={submit}>
          <label className="conn-field" htmlFor={addressId}>
            Address
          </label>
          <input
            id={addressId}
            className="conn-input"
            type="url"
            inputMode="url"
            spellCheck={false}
            value={address}
            onChange={(e) => setAddress(e.target.value)}
          />
          <p className="conn-meta">{HERMES_ADDRESS_HINT}</p>
          <label className="conn-field" htmlFor={keyId}>
            API key
          </label>
          <input
            id={keyId}
            className="conn-input"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={key}
            onChange={(e) => setKey(e.target.value)}
          />
          <p className="conn-meta">API_SERVER_KEY from ~/.hermes/.env. Semper keeps it in your keychain and never shows it again.</p>
          {connect.isError ? (
            <p className="conn-error" role="alert">
              {reason(connect.error) || "Semper could not connect Hermes."}
            </p>
          ) : null}
          <div className="conn-form-actions">
            <button type="submit" className="button" disabled={!key || connect.isPending}>
              {connect.isPending ? "Connecting" : "Connect"}
            </button>
            <button type="button" className="button button-quiet" onClick={() => setOpen(false)}>
              Cancel
            </button>
          </div>
        </form>
      ) : connected && status?.credentialSource !== "mock" ? (
        <button type="button" className="text-action conn-disconnect" disabled={disconnect.isPending} onClick={() => disconnect.mutate("hermes")}>
          {disconnect.isPending ? "Disconnecting" : "Disconnect"}
        </button>
      ) : null}
    </Row>
  );
}

/**
 * Claude Managed Agents (docs/CLAUDE_API.md): Connect asks for a Claude API
 * key and, optionally, the environment Semper starts its conversations in and
 * the workspace the key belongs to, so Console links land there (DECISIONS
 * 103). The key goes to the daemon once and is kept in the keychain; this form
 * forgets it as soon as Semper has it.
 */
function ClaudeRow({ platform, status, now }: { platform: Platform; status: ProviderStatus | undefined; now: Date }) {
  const lab = useLab();
  const connect = useConnectProvider();
  const disconnect = useDisconnectProvider();
  const retry = useRetryProvider();
  const [open, setOpen] = useState(false);
  const [key, setKey] = useState("");
  const [env, setEnv] = useState("");
  const [workspace, setWorkspace] = useState("");
  const keyId = useId();
  const envId = useId();
  const wsId = useId();
  const view = claudeConnection(status, now);
  const connected = Boolean(status?.credentialSource);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!key) return;
    connect.mutate(
      { provider: "claude", baseUrl: "", apiKey: key, environmentId: env.trim(), workspaceId: workspace.trim() },
      {
        onSuccess: () => {
          setKey("");
          setOpen(false);
        },
      },
    );
  };
  const failed = retry.isError
    ? `Semper could not try again: ${reason(retry.error) || "no answer"}.`
    : disconnect.isError
      ? `Semper could not disconnect Claude: ${reason(disconnect.error) || "no answer"}.`
      : undefined;

  return (
    <Row
      platform={platform}
      status={status}
      usage={status?.credentialSource ? platform.provider : undefined}
      view={view}
      meta={connected && status ? claudeMeta(status, lab) : undefined}
      busy={retry.isPending ? "Checking" : undefined}
      error={failed}
      hideAction={open}
      onAction={() => (view.action.kind === "connect" ? setOpen(true) : retry.mutate("claude"))}
    >
      {open ? (
        <form className="conn-form" aria-label="Connect Claude Managed Agents" onSubmit={submit}>
          <label className="conn-field" htmlFor={keyId}>
            API key
          </label>
          <input
            id={keyId}
            className="conn-input"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={key}
            onChange={(e) => setKey(e.target.value)}
          />
          <label className="conn-field" htmlFor={envId}>
            Environment (optional)
          </label>
          <input id={envId} className="conn-input" type="text" spellCheck={false} placeholder="env_..." value={env} onChange={(e) => setEnv(e.target.value)} />
          <label className="conn-field" htmlFor={wsId}>
            Workspace (optional)
          </label>
          <input
            id={wsId}
            className="conn-input"
            type="text"
            spellCheck={false}
            placeholder="wrkspc_..."
            value={workspace}
            onChange={(e) => setWorkspace(e.target.value)}
          />
          <p className="conn-meta">
            A key from the Claude Console, Settings, API keys. Semper keeps it in your keychain and never shows it again. The environment is where Semper
            starts its own conversation with an agent that has none yet. The workspace is the one the key belongs to, so Open in Claude lands there: copy
            its id from the Console's address bar, or paste the address. Leave it empty for the Default workspace.
          </p>
          {connect.isError ? (
            <p className="conn-error" role="alert">
              {reason(connect.error) || "Semper could not connect Claude."}
            </p>
          ) : null}
          <div className="conn-form-actions">
            <button type="submit" className="button" disabled={!key || connect.isPending}>
              {connect.isPending ? "Connecting" : "Connect"}
            </button>
            <button type="button" className="button button-quiet" onClick={() => setOpen(false)}>
              Cancel
            </button>
          </div>
        </form>
      ) : connected && status?.credentialSource !== "mock" ? (
        <button type="button" className="text-action conn-disconnect" disabled={disconnect.isPending} onClick={() => disconnect.mutate("claude")}>
          {disconnect.isPending ? "Disconnecting" : "Disconnect"}
        </button>
      ) : null}
    </Row>
  );
}

/**
 * Claude Code routines (docs/CLAUDE_API.md 6): each is added by its fire URL
 * and its own token, and listed with Remove. Semper can only start a routine;
 * the row says so, and never looks broken.
 */
function RoutinesRow({ platform, status }: { platform: Platform; status: ProviderStatus | undefined }) {
  const lab = useLab();
  const connect = useConnectProvider();
  const disconnect = useDisconnectProvider();
  const snap = useSnapshot();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [token, setToken] = useState("");
  const nameId = useId();
  const urlId = useId();
  const tokenId = useId();
  const routines = (snap.data?.bots ?? []).filter((b) => b.provider === "claude-routines" && !b.gone);
  const connected = Boolean(status?.credentialSource);
  const view = routinesConnection(status, routines.length);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!token || !url.trim()) return;
    connect.mutate(
      { provider: "claude-routines", baseUrl: url.trim(), apiKey: token, name: name.trim() },
      {
        onSuccess: () => {
          setToken("");
          setUrl("");
          setName("");
          setOpen(false);
        },
      },
    );
  };

  return (
    <Row
      platform={platform}
      status={status}
      usage={status?.credentialSource ? platform.provider : undefined}
      view={view}
      meta={connected && status ? routinesMeta(status, lab) : undefined}
      error={disconnect.isError ? `Semper could not remove the routine: ${reason(disconnect.error) || "no answer"}.` : undefined}
      hideAction={open}
      onAction={() => setOpen(true)}
    >
      {routines.length > 0 ? (
        <ul className="conn-items" aria-label="Routines">
          {routines.map((r) => (
            <li key={r.botKey} className="conn-item">
              <span>{r.name}</span>
              {status?.credentialSource !== "mock" ? (
                <button
                  type="button"
                  className="text-action"
                  aria-label={`Remove ${r.name}`}
                  disabled={disconnect.isPending}
                  onClick={() => disconnect.mutate({ provider: "claude-routines", botId: r.providerBotId })}
                >
                  Remove
                </button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
      {open ? (
        <form className="conn-form" aria-label="Add a Claude Code routine" onSubmit={submit}>
          <label className="conn-field" htmlFor={nameId}>
            Name
          </label>
          <input id={nameId} className="conn-input" type="text" value={name} onChange={(e) => setName(e.target.value)} />
          <label className="conn-field" htmlFor={urlId}>
            Fire URL
          </label>
          <input
            id={urlId}
            className="conn-input"
            type="url"
            inputMode="url"
            spellCheck={false}
            placeholder="https://api.anthropic.com/v1/claude_code/routines/trig_.../fire"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
          />
          <label className="conn-field" htmlFor={tokenId}>
            Token
          </label>
          <input
            id={tokenId}
            className="conn-input"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={token}
            onChange={(e) => setToken(e.target.value)}
          />
          <p className="conn-meta">
            Both come from the routine's API trigger at claude.ai/code/routines, which shows the token once. Semper keeps it in your keychain. Semper cannot
            check it without starting the routine: the first message you send tells.
          </p>
          {connect.isError ? (
            <p className="conn-error" role="alert">
              {reason(connect.error) || "Semper could not add the routine."}
            </p>
          ) : null}
          <div className="conn-form-actions">
            <button type="submit" className="button" disabled={!token || !url.trim() || connect.isPending}>
              {connect.isPending ? "Adding" : "Add"}
            </button>
            <button type="button" className="button button-quiet" onClick={() => setOpen(false)}>
              Cancel
            </button>
          </div>
        </form>
      ) : null}
    </Row>
  );
}

/**
 * Claude Desktop's local tasks (DECISIONS 087): one switch. Turning it on
 * sends no key; Semper reads Claude's folder on this computer, read only.
 */
function DesktopRow({ platform, status, now }: { platform: Platform; status: ProviderStatus | undefined; now: Date }) {
  const connect = useConnectProvider();
  const disconnect = useDisconnectProvider();
  const view = desktopConnection(status, now);
  const failed = connect.isError
    ? reason(connect.error) || "Semper could not turn it on."
    : disconnect.isError
      ? `Semper could not turn it off: ${reason(disconnect.error) || "no answer"}.`
      : undefined;
  return (
    <Row
      platform={platform}
      status={status}
      usage={status?.credentialSource ? platform.provider : undefined}
      view={view}
      meta={status?.credentialSource ? desktopMeta(status) : undefined}
      busy={connect.isPending ? "Turning on" : disconnect.isPending ? "Turning off" : undefined}
      error={failed}
      hideAction={status?.credentialSource === "mock"}
      onAction={() => (view.action.kind === "connect" ? connect.mutate({ provider: "claude-desktop" }) : disconnect.mutate("claude-desktop"))}
    />
  );
}

/**
 * A platform of the Semper connector (DECISIONS 198, 203): Claude Duet,
 * OpenAI dots or another MCP agent. Its agents report to Semper; Set up
 * opens the sheet with the numbered steps. The same row as every provider.
 */
function ConnectorRow({ platform, status }: { platform: Platform; status: ProviderStatus | undefined }) {
  const provider = platform.provider!;
  const setup = useConnectorSetup(provider);
  const snap = useSnapshot();
  // Opened from the Inbox, as when its address changed (DECISIONS 287), the sheet starts open.
  const [open, setOpen, row] = useSheet(provider);
  const agents = (snap.data?.bots ?? []).filter((b) => b.provider === provider).length;
  const reach = reachLine(
    useConnectorReach().find((r) => r.provider === provider),
    useNow(),
  );
  const view = connectorConnection(setup.data, status, agents, reach);
  const failed = setup.isError ? `Semper could not read the connector: ${reason(setup.error) || "no answer"}.` : undefined;
  return (
    <Row
      platform={platform}
      status={status}
      usage={setup.data?.on ? provider : undefined}
      view={view}
      meta={setup.data?.on && setup.data.connectorUrl ? `Its address: ${setup.data.connectorUrl}` : undefined}
      error={failed}
      hideAction={open}
      onAction={() => setOpen(true)}
    >
      <div ref={row}>{open ? <ConnectorSetup provider={provider} onClose={() => setOpen(false)} /> : null}</div>
    </Row>
  );
}

/**
 * The person's own bots on this computer (DECISIONS 353): there is nothing to
 * turn on, so the row is ready from the start, and its sheet has the line to copy.
 */
function OwnBotsRow({ platform, status }: { platform: Platform; status: ProviderStatus | undefined }) {
  const shell = useShell();
  const [open, setOpen, row] = useSheet(LOCAL_PROVIDER);
  const snap = useSnapshot();
  return (
    <Row platform={platform} view={ownConnection(status, snap.data?.bots ?? [])} hideAction={open} onAction={() => setOpen(true)}>
      <div ref={row}>
        {open ? (
          <ConnectOwnBot onLeave={() => shell.setSettingsOpen(false)}>
            <div className="conn-form-actions">
              <button type="button" className="button button-quiet" onClick={() => setOpen(false)}>
                Close
              </button>
            </div>
          </ConnectOwnBot>
        ) : null}
      </div>
    </Row>
  );
}

/** Claude's scheduled work no app can read: one honest line and where to find it (DECISIONS 088). */
function NoWayRow({ platform }: { platform: Platform }) {
  return (
    <Row platform={platform} view={plannedConnection(platform)} hideAction>
      {platform.link ? (
        <a className="text-action" href={platform.link.href} target="_blank" rel="noopener noreferrer">
          {platform.link.label}
        </a>
      ) : null}
    </Row>
  );
}

/**
 * Grok Bot (DECISIONS 175): its agents report to Semper. Connect opens the
 * guide, and so does the row once it is on.
 */
function GrokBotRow({ platform, status, statusError }: { platform: Platform; status: ProviderStatus | undefined; statusError?: string }) {
  const setup = useOfficialSetup();
  const [guide, setGuide] = useState(false);
  const on = setup.data?.on ?? false;
  const failed = statusError ?? (setup.isError ? `Semper could not read official mode: ${reason(setup.error) || "no answer"}.` : undefined);
  return (
    <Row
      platform={platform}
      status={status}
      usage={on ? OFFICIAL_PROVIDER : undefined}
      view={officialConnection(on, setup.data?.agents.length ?? 0, status)}
      error={failed}
      hideAction={guide}
      onAction={() => setGuide(true)}
    >
      {guide ? <OfficialSetup onClose={() => setGuide(false)} /> : null}
    </Row>
  );
}

/** The platforms Semper connects to and the ones that come soon: for the first run, where nothing is connected yet. */
export const CONNECTABLE: readonly Platform[] = PLATFORMS.filter((p) => p.availability === "live" || p.availability === "soon");

/**
 * Rows for these platforms, each with its status and what to click (DESIGN
 * 7.5). Settings lists every platform; the first run lists the ones Semper
 * connects to and the ones that come soon. Every provider gets the same row.
 * Grok Bot, Hermes Agent and the person's own bots come first, then Claude Duet,
 * OpenAI dots and Meta Muse, which say Soon until they are offered (DECISIONS
 * 405); one that is on already has its whole row. The rest fold under More platforms unless one is in use or needs you, which then shows after them
 * (DECISIONS 280). Every row stays a child of the one list, by key, so a row
 * that leaves the fold keeps its open form or setup.
 */
export function ConnectionList({ platforms }: { platforms: readonly Platform[] }) {
  const status = useProviderStatus();
  const now = useNow();
  const listId = useId();
  // Asked for a platform that folds away: the fold opens with it, or its sheet would be nowhere.
  const ask = useContext(OpenSetup);
  const folded = ask !== undefined && !comesFirst(ask.provider);
  const [moreOpen, setMoreOpen] = useState(folded);
  const [seen, setSeen] = useState(ask);
  if (seen !== ask) {
    setSeen(ask);
    if (folded) setMoreOpen(true);
  }
  const find = (id: string) => status.data?.providers.find((p) => p.provider === id);
  const on = useConnectorsOn(platforms.flatMap((p) => (p.provider && isConnectorProvider(p.provider) ? [p.provider] : [])));
  const inUse = (p: Platform) => p.provider !== undefined && platformInUse(find(p.provider), on.has(p.provider));
  const { shown, more } = foldPlatforms(platforms, (p) => p.id, inUse);
  const failed = status.isError ? `Semper could not read the status: ${reason(status.error) || "no answer"}. Check that Semper is running.` : undefined;

  const rowFor = (p: Platform): ReactNode => {
    if (p.note) return <NoWayRow key={p.id} platform={p} />;
    // Not offered yet: its row says so, unless it is on already or its setup was asked for by name.
    if (!offered(p) && !inUse(p) && ask?.provider !== p.provider) return <Row key={p.id} platform={p} view={plannedConnection(p)} />;
    if (p.provider === OFFICIAL_PROVIDER) return <GrokBotRow key={p.id} platform={p} status={find(p.provider)} statusError={failed} />;
    if (p.provider === "hermes") return <HermesRow key={p.id} platform={p} status={find("hermes")} now={now} />;
    if (p.provider === "claude") return <ClaudeRow key={p.id} platform={p} status={find("claude")} now={now} />;
    if (p.provider === "claude-routines") return <RoutinesRow key={p.id} platform={p} status={find("claude-routines")} />;
    if (p.provider === "claude-desktop") return <DesktopRow key={p.id} platform={p} status={find("claude-desktop")} now={now} />;
    if (p.provider === LOCAL_PROVIDER) return <OwnBotsRow key={p.id} platform={p} status={find(LOCAL_PROVIDER)} />;
    if (p.provider && isConnectorProvider(p.provider)) return <ConnectorRow key={p.id} platform={p} status={find(p.provider)} />;
    return <Row key={p.id} platform={p} view={plannedConnection(p)} />;
  };
  const place = (p: Platform, folded: boolean, row: ReactNode) => (
    <Fold.Provider key={p.id} value={folded ? { hidden: !moreOpen, id: foldedId(listId, p.id) } : SHOWN}>
      {row}
    </Fold.Provider>
  );
  const rows = [
    ...shown.map((p) => place(p, false, rowFor(p))),
    more.length > 0 ? (
      <li key="more-platforms" className="conn-more">
        <MoreToggle count={more.length} open={moreOpen} onToggle={() => setMoreOpen((o) => !o)} controls={more.map((p) => foldedId(listId, p.id))} />
      </li>
    ) : null,
    ...more.map((p) => place(p, true, rowFor(p))),
  ];
  return <ul className="conn-list">{rows}</ul>;
}

/** What official mode cannot show, said once (DECISIONS 175). */
function OfficialLimits() {
  return (
    <section className="settings-group" aria-labelledby="settings-official">
      <h4 id="settings-official">Official mode for Grok Bot</h4>
      <p className="settings-note">{LIMITS_NOTE}</p>
    </section>
  );
}

/** Settings, Connections: every platform, a word on official mode's limits, then a word on the demo source. */
export function Connections({ onUsage, setup }: { onUsage?: (provider: string) => void; /** A connector platform whose setup sheet opens at once. */ setup?: SetupAsk } = {}) {
  const demo = useIsDemo();
  return (
    <OpenUsage.Provider value={onUsage}>
      <p className="settings-lead">The platforms your agents are on.</p>
      <OpenSetup.Provider value={setup}>
        <ConnectionList platforms={PLATFORMS} />
      </OpenSetup.Provider>
      <OfficialLimits />
      {demo ? (
        <section className="settings-group" aria-labelledby="settings-demo">
          <h4 id="settings-demo">Demo data</h4>
          <p className="settings-note">Semper is showing made-up agents. Replies are scripted, and nothing reaches a real agent.</p>
        </section>
      ) : null}
    </OpenUsage.Provider>
  );
}
