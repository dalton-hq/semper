// Connecting a bot of the person's own that runs on this computer (DECISIONS
// 353, DESIGN 7.19): what kind it is, the one line to copy, and a light that
// turns when it says its first word. There is nothing to turn on. The same in
// Settings, Connections and on its own page, /bots/connect.
import { useId, useState, type ReactNode } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";
import type { Bot } from "../gen/semper/v1/semper_pb";
import { useOwnBotSetup, useSnapshot } from "../lib/data";
import {
  OWN_KINDS,
  TALKERS,
  agentJson,
  agentLines,
  agentMessage,
  connectLine,
  firstWord,
  insideLines,
  listenLine,
  ownBotsOf,
  runLine,
  type OwnCommand,
  type OwnKind,
} from "../lib/ownBots";
import { FIRST_WORDS } from "../lib/connector";
import { useShell } from "../lib/shell";
import { LightShape } from "./Light";
import { CopyButton, Copyable } from "./OfficialSetup";

/** Why the line cannot show here: a phone asks for what only the computer says. */
function whyNot(e: unknown): string {
  if (e instanceof ConnectError && (e.code === Code.PermissionDenied || e.code === Code.Unauthenticated))
    return "Do this on the computer the bot runs on: open Semper there, then New bot, Connect one you have.";
  if (e instanceof ConnectError) return e.rawMessage;
  return "Semper could not read where its command is. Check that Semper is running.";
}

function Field({ label, value, placeholder, onChange, wide = false }: {
  label: string;
  value: string;
  placeholder: string;
  onChange: (v: string) => void;
  wide?: boolean;
}) {
  const id = useId();
  return (
    <div className={wide ? "own-field own-field-wide" : "own-field"}>
      <label className="conn-field" htmlFor={id}>
        {label}
      </label>
      <input id={id} className="conn-input" type="text" autoComplete="off" autoCapitalize="none" spellCheck={false} value={value} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} />
    </div>
  );
}

/** A line for the terminal, whole, with Copy beside its own words. */
function Line({ text, label }: { text: string; label: string }) {
  return (
    <div className="own-line">
      <pre>
        <code>{text}</code>
      </pre>
      <CopyButton text={text} label={label} />
    </div>
  );
}

function AnAgent({ c }: { c: OwnCommand }) {
  const message = agentMessage(c);
  return (
    <>
      <p className="settings-note">
        Claude Code, Codex, Gemini CLI, Copilot CLI, Grok Build. Run this in your terminal. It finds the ones you have, shows what it will add, and asks before
        each.
      </p>
      <Line text={connectLine(c)} label="Copy the line" />
      <p className="settings-note">Then start the agent again and tell it:</p>
      <Line text={FIRST_WORDS} label="Copy the words" />
      <details className="connector-other-door">
        <summary>Another agent, or do it yourself</summary>
        <p className="settings-note">Any agent that can use MCP tools. Send it this, and it sets itself up:</p>
        <Line text={message} label="Copy the message" />
        {agentLines(c).map((a) => (
          <div key={a.id} className="own-way">
            <p className="settings-note">{a.label}, in your terminal:</p>
            <Copyable text={a.line} />
          </div>
        ))}
        <p className="settings-note">Any other agent, in its MCP settings:</p>
        <Line text={agentJson(c)} label="Copy the settings" />
      </details>
    </>
  );
}

function AScript({ c }: { c: OwnCommand }) {
  const [name, setName] = useState("");
  const [command, setCommand] = useState("");
  const inside = insideLines(c);
  return (
    <>
      <p className="settings-note">
        A script, a cron job, anything you start from a terminal. Semper shows when it started, how it ended and the end of what it printed, and tells you when
        it fails.
      </p>
      <div className="own-fields">
        <Field label="Name" value={name} placeholder="backup" onChange={setName} />
        <Field label="Its command" value={command} placeholder="./backup.sh" onChange={setCommand} wide />
      </div>
      <Line text={runLine(c, name, command)} label="Copy the line" />
      <p className="settings-note">
        Run that instead, or put it in your crontab with the full path of your script. It prints and ends just as before, and runs the same while Semper is
        closed.
      </p>
      <details className="connector-other-door">
        <summary>Let it say more, or ask you something</summary>
        <p className="settings-note">Inside the script. Say what it did:</p>
        <Copyable text={inside.report} />
        <p className="settings-note">Ask you, here and on your phone, and wait for your answer:</p>
        <Copyable text={inside.ask} />
      </details>
    </>
  );
}

/** The prompt for the coding agent in a bot's own project (DECISIONS 387): the daemon writes it, as semper connect --prompt does. */
function OwnCode({ prompt }: { prompt: string }) {
  return (
    <>
      <p className="settings-note">
        An app, a service or a bot you build. Paste this to the coding agent in its folder. It says how the code reports to you, asks you something and gets your
        answer, and how to test it.
      </p>
      {prompt ? <Line text={prompt} label="Copy the prompt" /> : <p className="settings-note">This Semper has no prompt to give. Update Semper on this computer.</p>}
    </>
  );
}

function ATalker({ c }: { c: OwnCommand }) {
  const [pick, setPick] = useState(TALKERS[0]!);
  const [name, setName] = useState("");
  const [command, setCommand] = useState("");
  const group = useId();
  return (
    <>
      <p className="settings-note">What you write to it in Semper goes to the command, and what the command prints is its answer.</p>
      <div className="segmented" role="radiogroup" aria-label="What answers">
        {TALKERS.map((t) => (
          <label key={t.id} className="segment">
            <input
              type="radio"
              name={group}
              checked={pick.id === t.id}
              onChange={() => {
                setPick(t);
                setCommand("");
              }}
            />
            <span>{t.label}</span>
          </label>
        ))}
      </div>
      <div className="own-fields">
        <Field label="Name" value={name} placeholder={pick.name} onChange={setName} />
        <Field label="Its command" value={command} placeholder={pick.command} onChange={setCommand} wide />
      </div>
      <Line text={listenLine(c, name || pick.name, command || pick.command)} label="Copy the line" />
      <p className="settings-note">
        Run it in a terminal, in the folder it should work in. It answers for as long as that runs. The command does what it is allowed to do on this computer,
        without asking in Semper first: you decide what that is.
      </p>
    </>
  );
}

function Elsewhere() {
  const shell = useShell();
  return (
    <>
      <p className="settings-note">
        A bot in the cloud or on another computer reaches Semper over the internet, so it gets an address and you allow it once. For Claude Duet, OpenAI dots,
        Meta Muse, Rakazo, Grok Bot and Hermes Agent, use their own row in Settings, Connections. For anything else:
      </p>
      <p>
        <button type="button" className="button" onClick={() => shell.openSettingsAt("connections", "mcp-agent")}>
          Set up another MCP agent
        </button>
      </p>
    </>
  );
}

/** Waiting for the first word, then who said it. */
function FirstWord({ onLeave }: { onLeave?: () => void }) {
  const bots = useSnapshot().data?.bots;
  // Who was here when this opened: a new name, or a new word from one of them, is the answer.
  const [since] = useState(() => new Date());
  const [known, setKnown] = useState<ReadonlySet<string>>();
  if (!known && bots) setKnown(new Set(ownBotsOf(bots).map((b) => b.botKey)));
  const spoke: Bot | undefined = known && bots ? firstWord(bots, known, since) : undefined;
  return (
    <p className="own-first settings-line" role="status">
      <span className="light-slot">
        <LightShape state={spoke ? "ran" : "working"} />
      </span>
      {spoke ? (
        <>
          <span>{spoke.name} is in Semper.</span>
          <Link to="/agent/$botKey" params={{ botKey: spoke.botKey }} className="text-action text-action-strong" onClick={onLeave}>
            Open {spoke.name}
          </Link>
        </>
      ) : (
        "Waiting for its first word. This changes by itself."
      )}
    </p>
  );
}

export function ConnectOwnBot({ onLeave, children }: { /** Called as a link here is followed: Settings closes. */ onLeave?: () => void; children?: ReactNode }) {
  const setup = useOwnBotSetup();
  const [kind, setKind] = useState<OwnKind>("agent");
  const group = useId();
  return (
    <section className="official-setup own-bots" aria-label="Connect your own bot">
      <div className="segmented own-kinds" role="radiogroup" aria-label="What it is">
        {OWN_KINDS.map((k) => (
          <label key={k.id} className="segment">
            <input type="radio" name={group} checked={kind === k.id} onChange={() => setKind(k.id)} />
            <span>{k.label}</span>
          </label>
        ))}
      </div>
      {kind === "elsewhere" ? (
        <Elsewhere />
      ) : setup.isPending ? (
        <p className="settings-note">Looking for Semper's command.</p>
      ) : setup.isError ? (
        <p className="settings-note" role="alert">
          {whyNot(setup.error)}
        </p>
      ) : (
        <>
          {kind === "agent" ? (
            <AnAgent c={setup.data} />
          ) : kind === "script" ? (
            <AScript c={setup.data} />
          ) : kind === "app" ? (
            <OwnCode prompt={setup.data.prompt} />
          ) : (
            <ATalker c={setup.data} />
          )}
          <FirstWord onLeave={onLeave} />
        </>
      )}
      {children}
    </section>
  );
}
