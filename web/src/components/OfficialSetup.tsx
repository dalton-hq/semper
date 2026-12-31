// Official mode's short guided setup (DECISIONS 175, DESIGN 7.5): Semper's MCP
// server, the person's Tailscale, the connector in Grok Bot, the Auto Review
// rule, the skill, each agent's line and routine, then a test. Semper runs
// nothing on the person's computer for them: it shows the commands to run.
import { useId, useState, type FormEvent, type ReactNode } from "react";
import { ConnectError } from "@connectrpc/connect";
import type { OfficialAgent } from "../gen/semper/v1/semper_pb";
import { useOfficialSetup, useSetOfficialAgent, useSetUpOfficial, useSnapshot, useTurnOffOfficial } from "../lib/data";
import { SHARED_LINE } from "../lib/connector";
import { CONNECTOR_PLACEHOLDER, OFFICIAL_STEPS, RUNS_NOTE, checkedIn, deepLink, heldLine } from "../lib/official";
import { clock } from "../lib/time";
import { LightShape } from "./Light";

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

/** A Copy button: the browser's clipboard where there is one. Says when it copied. */
export function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  const can = typeof navigator !== "undefined" && navigator.clipboard !== undefined;
  if (!can) return null;
  return (
    <button
      type="button"
      className="text-action"
      onClick={() => {
        void navigator.clipboard.writeText(text).then(
          () => setCopied(true),
          () => setCopied(false),
        );
      }}
    >
      {copied ? "Copied" : label}
    </button>
  );
}

/** A line to copy as it is: a command, an address, a rule. */
export function Copyable({ text, label }: { text: string; label?: string }) {
  return (
    <p className="official-copy">
      <code>{text}</code>
      <CopyButton text={text} label={label} />
    </p>
  );
}

function Step({ id, children }: { id: (typeof OFFICIAL_STEPS)[number]["id"]; children: ReactNode }) {
  const n = OFFICIAL_STEPS.findIndex((s) => s.id === id);
  const step = OFFICIAL_STEPS[n]!;
  return (
    <li className="official-step" aria-label={step.title}>
      <h5>
        <span className="num">{n + 1}.</span> {step.title}
      </h5>
      {children}
    </li>
  );
}

/** The server and its key: on, the key once, then only "a key is set". */
function TurnOn({ on, hasKey, port, listenError, demo }: { on: boolean; hasKey: boolean; port: number; listenError: string; demo: boolean }) {
  const turnOn = useSetUpOfficial();
  const [shown, setShown] = useState("");
  const [asking, setAsking] = useState(false);
  const go = (newKey: boolean) =>
    turnOn.mutate(newKey, {
      onSuccess: (res) => {
        setAsking(false);
        if (res.key) setShown(res.key);
      },
    });
  return (
    <Step id="on">
      {on ? (
        <p className="settings-line">
          <span className="light-slot">
            <LightShape state={listenError ? "failed" : "ran"} />
          </span>
          {listenError ? listenError : `On, at 127.0.0.1:${port}, its own port. It reaches nothing of the app.`}
        </p>
      ) : (
        <>
          <p className="settings-note">Semper's MCP server takes your agents' reports on its own port. Every call needs this installation's key.</p>
          <button type="button" className="button button-primary" disabled={turnOn.isPending} onClick={() => go(false)}>
            {turnOn.isPending ? "Turning on" : "Turn on"}
          </button>
        </>
      )}
      {shown ? (
        <div className="official-key" role="status">
          <p className="settings-note">
            Your key, shown once. Paste it into Grok Bot's connector in step 3. Semper keeps it in your keychain and never shows it again.
            {demo ? " The demo's key is made up and opens nothing." : ""}
          </p>
          <Copyable text={shown} label="Copy the key" />
          <button type="button" className="text-action" onClick={() => setShown("")}>
            Done, hide the key
          </button>
        </div>
      ) : on && hasKey ? (
        asking ? (
          <p className="settings-line">
            Make a new key? The old one stops working at once, so paste the new one into Grok Bot.
            <button type="button" className="text-action text-action-strong" disabled={turnOn.isPending} onClick={() => go(true)}>
              Make a new key
            </button>
            <button type="button" className="text-action" onClick={() => setAsking(false)}>
              Keep this one
            </button>
          </p>
        ) : (
          <p className="settings-line">
            A key is set.
            <button type="button" className="text-action" onClick={() => setAsking(true)}>
              Make a new key
            </button>
          </p>
        )
      ) : null}
      {turnOn.isError ? (
        <p className="conn-error" role="alert">
          {reason(turnOn.error) || "Semper could not turn official mode on."}
        </p>
      ) : null}
    </Step>
  );
}

/** One agent: the message to send it, its routine, its share link. The routine's key is write only. */
function AgentSetup({ agent }: { agent: OfficialAgent }) {
  const save = useSetOfficialAgent();
  const [url, setUrl] = useState("");
  const [key, setKey] = useState("");
  const [link, setLink] = useState("");
  const ids = { url: useId(), key: useId(), link: useId() };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      { key: agent.key, webhookUrl: url.trim() || undefined, webhookKey: key.trim() || undefined, shareLink: link.trim() || undefined },
      {
        onSuccess: () => {
          setUrl("");
          setKey("");
          setLink("");
        },
        // The key is never kept here, even when the save was refused.
        onError: () => setKey(""),
      },
    );
  };
  const open = deepLink(agent.appBotId, "");
  return (
    <li className="official-agent" aria-label={agent.key}>
      <p className="settings-line">
        <strong>{agent.key}</strong>
        <span className="conn-meta">{agent.hasWebhook ? "Answers go to its Semper inbox routine." : heldLine(agent.key)}</span>
        {open ? (
          <a className="text-action" href={open}>
            Open in Grok Bot
          </a>
        ) : null}
      </p>
      <p className="settings-note">Send it this message once:</p>
      <Copyable text={agent.agentLine} />
      <p className="settings-note">Then, for answers that start a run at once, ask it for its routine:</p>
      <Copyable text={agent.routineMessage} />
      <form className="conn-form" aria-label={`Set up ${agent.key}`} onSubmit={submit}>
        <label className="conn-field" htmlFor={ids.url}>
          Its routine's webhook address (POST to)
        </label>
        <input id={ids.url} className="conn-input" value={url} placeholder={agent.webhookUrl || "https://..., as Grok Bot shows it"} onChange={(e) => setUrl(e.target.value)} />
        <label className="conn-field" htmlFor={ids.key}>
          Its routine's key
        </label>
        <input id={ids.key} className="conn-input" type="password" autoComplete="off" value={key} onChange={(e) => setKey(e.target.value)} />
        <label className="conn-field" htmlFor={ids.link}>
          Its share link, for Open in Grok Bot (optional)
        </label>
        <input id={ids.link} className="conn-input" value={link} placeholder={agent.appBotId || ""} onChange={(e) => setLink(e.target.value)} />
        <div className="conn-form-actions">
          <button type="submit" className="button" disabled={save.isPending || (url.trim() === "" && key.trim() === "" && link.trim() === "")}>
            {save.isPending ? "Saving" : "Save"}
          </button>
          {agent.hasWebhook ? (
            <button type="button" className="button button-quiet" disabled={save.isPending} onClick={() => save.mutate({ key: agent.key, removeWebhook: true })}>
              Remove its routine
            </button>
          ) : null}
        </div>
        {save.isError ? (
          <p className="conn-error" role="alert">
            {reason(save.error) || "Semper could not save it."}
          </p>
        ) : null}
      </form>
    </li>
  );
}

/** A new agent by its Semper id: it then gets its line and routine. */
function AddAgent() {
  const save = useSetOfficialAgent();
  const [key, setKey] = useState("");
  const id = useId();
  return (
    <form
      className="conn-form"
      aria-label="Add an agent"
      onSubmit={(e) => {
        e.preventDefault();
        if (key.trim()) save.mutate({ key: key.trim() }, { onSuccess: () => setKey("") });
      }}
    >
      <label className="conn-field" htmlFor={id}>
        An agent's Semper id, like blog
      </label>
      <input id={id} className="conn-input" value={key} onChange={(e) => setKey(e.target.value)} />
      <div className="conn-form-actions">
        <button type="submit" className="button" disabled={save.isPending || key.trim() === ""}>
          Add agent
        </button>
      </div>
      {save.isError ? (
        <p className="conn-error" role="alert">
          {reason(save.error) || "Semper could not add it."}
        </p>
      ) : null}
    </form>
  );
}

/** "Test it": waits for the first check-in after the click, from the live snapshot. */
function TestIt() {
  const snap = useSnapshot();
  const [since, setSince] = useState<Date | undefined>();
  const found = since ? checkedIn(snap.data?.bots ?? [], since) : undefined;
  return (
    <Step id="test">
      <p className="settings-note">Ask one agent to call semper_checkin. Semper shows it here as soon as it arrives.</p>
      {since === undefined ? (
        <button type="button" className="button" onClick={() => setSince(new Date())}>
          Test it
        </button>
      ) : found ? (
        <p className="settings-line" role="status">
          <span className="light-slot">
            <LightShape state="ran" />
          </span>
          {found.name} checked in at {clock(found.at)}.
        </p>
      ) : (
        <p className="settings-line" role="status">
          <span className="light-slot">
            <LightShape state="working" />
          </span>
          Waiting for the first check-in...
          <button type="button" className="text-action" onClick={() => setSince(undefined)}>
            Stop waiting
          </button>
        </p>
      )}
    </Step>
  );
}

/**
 * The guide, under Grok Bot's row.
 */
export function OfficialSetup({ onClose }: { onClose: () => void }) {
  const base = useOfficialSetup(false);
  const [checkTs, setCheckTs] = useState(false);
  const checked = useOfficialSetup(true, checkTs);
  const turnOff = useTurnOffOfficial();
  const [askOff, setAskOff] = useState(false);
  const st = (checkTs ? checked.data : undefined) ?? base.data;
  if (base.isPending) return <p className="settings-note">Reading official mode.</p>;
  if (!st) return <p className="field-error">Semper could not read official mode: {reason(base.error) || "no answer"}.</p>;
  if (!st.available) return <p className="settings-note">{st.whyNot}</p>;
  const ts = checkTs ? checked.data?.tailscale : undefined;
  const header = `${st.headerPrefix}${"<the key from step 1>"}`;
  return (
    <section className="official-setup" aria-label="Official mode setup">
      <p className="settings-note">Your agents report to Semper through its tools, and your answers go back through each agent's own routine. Semper never reads Grok Bot.</p>
      <ol className="official-steps">
        <TurnOn on={st.on} hasKey={st.hasKey} port={st.port} listenError={st.listenError} demo={st.demo} />
        <Step id="tailscale">
          <p className="settings-note">For a private connection, connect your tailnet in Grok Bot's Tailscale plugin and use Tailscale Serve.</p>
          {ts ? (
            <p className="settings-line" role="status">
              <span className="light-slot">
                <LightShape state={ts.problem ? "failed" : "ran"} />
              </span>
              {ts.problem || `Tailscale is on and signed in, as ${ts.dnsName}.`}
            </p>
          ) : null}
          <button type="button" className="text-action" disabled={checked.isFetching} onClick={() => (checkTs ? void checked.refetch() : setCheckTs(true))}>
            {checked.isFetching ? "Looking" : checkTs ? "Look again" : "Look at Tailscale"}
          </button>
          <p className="settings-note">Semper runs nothing for you: run this in Terminal.</p>
          <Copyable text={st.serveCommand} />
          <p className="settings-note">
            To close it later: <code>tailscale serve --https=443 off</code>. {SHARED_LINE}
          </p>
          <details className="receipts-skill">
            <summary>Tailscale plugin unavailable?</summary>
            <p className="settings-note">
              Tailscale Funnel makes the connector reachable from the public internet. Grok Bot still needs your key. Keep it private.
              If you accept this, run the command below instead of Tailscale Serve. Use the same address in step 3.
            </p>
            <Copyable text={`tailscale funnel --bg ${st.port}`} />
            <p className="settings-note">To turn off Funnel, run <code>tailscale funnel --https=443 off</code>. {SHARED_LINE}</p>
          </details>
        </Step>
        <Step id="connector">
          <p className="settings-note">In Grok Bot: Connect apps, then Add a custom connector, then Remote HTTPS. Name it Semper, with this address and one header.</p>
          <Copyable text={st.connectorUrl || CONNECTOR_PLACEHOLDER} />
          <p className="settings-line">
            Header <code>{st.headerName}</code>, value <code>{header}</code>
          </p>
        </Step>
        <Step id="review">
          <p className="settings-note">In Grok Bot's Auto Review settings, add this Custom Rule, set to Allow automatically:</p>
          <Copyable text={st.autoReviewRule} />
        </Step>
        <Step id="skill">
          <p className="settings-note">It tells your agents when to report, when to ask you, and when to ask for your approval first.</p>
          <p className="settings-note">Ask any agent to save it as a skill named Report to Semper. Every agent shares it. After an update, save it again.</p>
          <details className="receipts-skill">
            <summary>The skill</summary>
            <pre>
              <code>{st.skill}</code>
            </pre>
          </details>
          <CopyButton text={st.skill} label="Copy the skill" />
        </Step>
        <Step id="agents">
          <p className="settings-note">{RUNS_NOTE}</p>
          <p className="settings-note">Without a routine, answers wait in Semper until the agent checks in.</p>
          <ul className="official-agents">
            {st.agents.map((a) => (
              <AgentSetup key={a.key} agent={a} />
            ))}
          </ul>
          <AddAgent />
        </Step>
        <TestIt />
      </ol>
      <div className="conn-form-actions">
        <button type="button" className="button button-quiet" onClick={onClose}>
          Close the guide
        </button>
        {st.on ? (
          askOff ? (
            <span className="settings-line">
              Turn official mode off? Grok Bot's agents can no longer reach Semper, and the key stops working.
              <button type="button" className="text-action text-action-strong" disabled={turnOff.isPending} onClick={() => turnOff.mutate(undefined, { onSuccess: () => setAskOff(false) })}>
                Turn it off
              </button>
              <button type="button" className="text-action" onClick={() => setAskOff(false)}>
                Keep it on
              </button>
            </span>
          ) : (
            <button type="button" className="text-action" onClick={() => setAskOff(true)}>
              Turn off official mode
            </button>
          )
        ) : null}
      </div>
      {turnOff.isError ? (
        <p className="conn-error" role="alert">
          {reason(turnOff.error) || "Semper could not turn official mode off."}
        </p>
      ) : null}
    </section>
  );
}
