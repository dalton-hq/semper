// Settings, Mailboxes (DECISIONS 218, 221): the mailboxes hooks listen to,
// each with its light and what Semper does with it; connect one with an app
// password, which goes to the keychain only; and pause every hook at once.
import { useId, useState, type FormEvent } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { HookState, type Mailbox, type MailboxPreset } from "../gen/semper/v1/semper_pb";
import { useConnectMailbox, useDisconnectMailbox, useHooks, useMailboxes, useSetHookState } from "../lib/data";
import { mailboxLight, mailboxStateWords } from "../lib/hooks";
import { LIGHT_WORDS } from "../lib/lights";
import { LightShape } from "./Light";

function why(err: unknown): string {
  return err ? ConnectError.from(err).rawMessage : "";
}

export function Mailboxes() {
  const boxes = useMailboxes();
  const hooks = useHooks();
  const pauseAll = useSetHookState();
  // The mailbox the connect form is open for: "new", a mailbox id to sign in again, or none.
  const [connecting, setConnecting] = useState<string | undefined>(undefined);
  if (boxes.isPending) return <p className="settings-note">Reading the mailboxes.</p>;
  if (boxes.isError) {
    const none = boxes.error instanceof ConnectError && boxes.error.code === Code.Unimplemented;
    return <p className="settings-note">{none ? "Hooks are not available in this Semper." : why(boxes.error)}</p>;
  }
  const { mailboxes, presets } = boxes.data;
  const on = (hooks.data?.hooks ?? []).filter((h) => h.state === HookState.ON).length;
  return (
    <>
      <p className="settings-note">
        Hooks send an agent the mail that matches their rule. Semper signs in with an app password, only reads, and never marks, moves or sends mail.
      </p>
      {mailboxes.length === 0 && connecting !== "new" ? <p className="settings-note">No mailbox yet.</p> : null}
      <ul className="settings-list" aria-label="Mailboxes">
        {mailboxes.map((m) => (
          <li key={m.id}>
            {connecting === m.id ? (
              <ConnectForm presets={presets} again={m} onDone={() => setConnecting(undefined)} />
            ) : (
              <MailboxRow m={m} onSignIn={() => setConnecting(m.id)} />
            )}
          </li>
        ))}
      </ul>
      {connecting === "new" ? (
        <ConnectForm presets={presets} onDone={() => setConnecting(undefined)} />
      ) : connecting === undefined ? (
        <button type="button" className="button" onClick={() => setConnecting("new")}>
          Connect a mailbox
        </button>
      ) : null}
      <div className="settings-group">
        <p className="settings-line">Every hook</p>
        <p className="settings-note">
          {hooks.data?.doorUrl ? `Webhooks post to ${hooks.data.doorUrl}, on this computer only. ` : ""}
          {on === 0 ? "No hook is on." : on === 1 ? "1 hook is on." : `${on} hooks are on.`}
        </p>
        {on > 0 ? (
          <button type="button" className="button button-quiet" disabled={pauseAll.isPending} onClick={() => pauseAll.mutate({ all: true, state: HookState.PAUSED })}>
            Pause every hook
          </button>
        ) : null}
        {pauseAll.error ? <p className="field-error">{why(pauseAll.error)}</p> : null}
      </div>
    </>
  );
}

function MailboxRow({ m, onSignIn }: { m: Mailbox; onSignIn: () => void }) {
  const [asking, setAsking] = useState(false);
  const disconnect = useDisconnectMailbox();
  const light = mailboxLight(m);
  return (
    <div className="routine" role="group" aria-label={m.address}>
      <div className="routine-head">
        <p className="routine-name">{m.address}</p>
        <p className="routine-state">
          <span className="light-slot">
            <LightShape state={light} />
          </span>
          {mailboxStateWords(m)}
          <span className="sr-only">, {LIGHT_WORDS[light]}</span>
        </p>
      </div>
      <p className="routine-when">
        {m.host}, {m.hooks === 1 ? "1 hook" : `${m.hooks} hooks`}
      </p>
      {m.note ? <p className="routine-desc">{m.note}</p> : null}
      {m.verifiesSenders ? null : (
        <p className="routine-cannot">Semper can't check who sent mail on this server, so every match waits for your click.</p>
      )}
      {asking ? (
        <div className="deadline-confirm">
          <p>Disconnect {m.address}? Semper forgets its app password. Its hooks match nothing until you connect it again.</p>
          {disconnect.error ? <p className="field-error">{why(disconnect.error)}</p> : null}
          <div className="deadline-actions">
            <button type="button" className="button" disabled={disconnect.isPending} onClick={() => disconnect.mutate(m.id)}>
              Disconnect it
            </button>
            <button type="button" className="button button-quiet" onClick={() => setAsking(false)}>
              Keep it
            </button>
          </div>
        </div>
      ) : (
        <div className="deadline-actions">
          {m.state === "signed_out" ? (
            <button type="button" className="button" onClick={onSignIn}>
              Sign in again
            </button>
          ) : null}
          <button type="button" className="button button-quiet" onClick={() => setAsking(true)}>
            Disconnect
          </button>
        </div>
      )}
    </div>
  );
}

/** Connect a mailbox, or sign one in again with a new app password. The password goes to the keychain only. */
function ConnectForm({ presets, again, onDone }: { presets: readonly MailboxPreset[]; again?: Mailbox; onDone: () => void }) {
  const uid = useId();
  const field = (s: string) => `${uid}-${s}`;
  const connect = useConnectMailbox();
  const [preset, setPreset] = useState(again?.preset ?? presets[0]?.id ?? "other");
  const [address, setAddress] = useState(again?.address ?? "");
  const [host, setHost] = useState(again?.host ?? "");
  const [port, setPort] = useState(again?.port || 993);
  const [password, setPassword] = useState("");
  const p = presets.find((x) => x.id === preset);
  const other = !p?.host;
  const canConnect = address.trim() !== "" && password !== "" && (!other || host.trim() !== "") && !connect.isPending;
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!canConnect) return;
    connect.mutate(
      { preset, address: address.trim(), host: other ? host.trim() : "", port: other ? port : 0, appPassword: password, aliases: again?.aliases ?? [] },
      {
        // The password leaves the form either way: it is never kept here.
        onSettled: () => setPassword(""),
        onSuccess: onDone,
      },
    );
  };
  return (
    <form className="deadline-form" aria-label={again ? `Sign in ${again.address} again` : "Connect a mailbox"} onSubmit={onSubmit} noValidate>
      <p className="deadline-form-title">{again ? "Sign in again" : "Connect a mailbox"}</p>
      {again ? null : (
        <>
          <div className="field">
            <label htmlFor={field("preset")}>Mail service</label>
            <select id={field("preset")} className="input" value={preset} onChange={(e) => setPreset(e.target.value)}>
              {presets.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label htmlFor={field("address")}>Email address</label>
            <input id={field("address")} className="input" type="email" autoComplete="off" value={address} onChange={(e) => setAddress(e.target.value)} />
          </div>
          {other ? (
            <div className="field-row">
              <div className="field">
                <label htmlFor={field("host")}>IMAP server</label>
                <input id={field("host")} className="input" value={host} placeholder="imap.example.org" onChange={(e) => setHost(e.target.value)} />
              </div>
              <div className="field">
                <label htmlFor={field("port")}>Port</label>
                <input id={field("port")} className="input num" type="number" min={1} max={65535} value={port} onChange={(e) => setPort(Number(e.target.value) || 993)} />
              </div>
            </div>
          ) : null}
        </>
      )}
      <div className="field">
        <label htmlFor={field("password")}>App password</label>
        <input
          id={field("password")}
          className="input"
          type="password"
          autoComplete="new-password"
          spellCheck={false}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
        <p className="field-note">
          Not your account's password: a separate one the mail service makes for one app.{" "}
          {p?.helpUrl ? (
            <a href={p.helpUrl} target="_blank" rel="noreferrer">
              Make an app password for {p.name}
            </a>
          ) : null}
        </p>
      </div>
      <p className="field-note">Semper signs in over a checked TLS connection and keeps the password in your keychain. It is never shown again.</p>
      {p && !p.verifiesSenders ? <p className="field-note">Semper can't check who sent mail on {p.name === "Other" ? "this server" : p.name}, so every match waits for your click.</p> : null}
      {connect.error ? (
        <p className="field-error" role="alert">
          {why(connect.error)}
        </p>
      ) : null}
      <div className="deadline-form-actions">
        <button type="submit" className="button button-primary" disabled={!canConnect}>
          {connect.isPending ? "Checking" : again ? "Sign in" : "Connect"}
        </button>
        <button type="button" className="button button-quiet" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}
