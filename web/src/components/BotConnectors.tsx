// The connectors of Semper's own bots (DECISIONS 341, 342): remote MCP
// servers the person adds. The same pieces serve New bot, where a bot picks
// the ones it may use, and Settings, where they are managed. A token is
// write only: it goes to the daemon once, then to the keychain.
import { useEffect, useId, useImperativeHandle, useRef, useState, type ChangeEvent, type KeyboardEvent, type RefObject } from "react";
import { ConnectError } from "@connectrpc/connect";
import { BotConnectorState, type BotConnector, type SemperBot } from "../gen/semper/v1/semper_pb";
import { andList, asksFirst, connectorHost, connectorLight, connectorState, signInPage, toolsLine, usedBy } from "../lib/bots";
import { KNOWN_CONNECTORS, knownAt, knownLine, type KnownConnector } from "../lib/knownConnectors";
import { useAddBotConnector, useRemoveBotConnector, useSemperBots, useSetBotConnector, useSignInBotConnector } from "../lib/data";
import { LightShape } from "./Light";

function why(err: unknown): string {
  return err ? ConnectError.from(err).rawMessage : "";
}

/** A connector's state, as a light and its words. */
export function ConnectorState({ c }: { c: BotConnector }) {
  return (
    <span className="bot-conn-state">
      <span className="light-slot">
        <LightShape state={connectorLight(c)} />
      </span>
      {connectorState(c)}
    </span>
  );
}

/**
 * Sign in to a connector: Semper asks its server for the page, and opens it
 * in the browser. A browser can block a page opened that late, so the link
 * stays. Semper sees the end of the sign-in by itself.
 */
export function ConnectorSignIn({ c, label = "Sign in" }: { c: BotConnector; label?: string }) {
  const signIn = useSignInBotConnector();
  const page = signInPage(signIn.data);
  const waiting = page !== undefined && c.state !== BotConnectorState.READY;
  useSemperBots(waiting);
  const start = () =>
    signIn.mutate(c.id, {
      onSuccess: (url) => {
        const at = signInPage(url);
        if (at) window.open(at, "_blank", "noopener,noreferrer");
      },
    });
  return (
    <>
      <button type="button" className="button" disabled={signIn.isPending} onClick={start}>
        {signIn.isPending ? "Asking" : label}
      </button>
      {waiting ? (
        <p className="field-note bot-conn-wait" role="status">
          Finish in your browser. If no page opened,{" "}
          <a href={page} target="_blank" rel="noopener noreferrer">
            open the sign-in page
          </a>
          .
        </p>
      ) : null}
      {signIn.isError ? (
        <p className="field-error" role="alert">
          {why(signIn.error)}
        </p>
      ) : null}
      {signIn.isSuccess && !page ? <p className="field-error">Its sign-in page has no safe address, so Semper does not open it.</p> : null}
    </>
  );
}

/** What the form around AddConnector can ask of it. */
export interface AddingConnector {
  /** Nothing is picked or typed. */
  empty: () => boolean;
  /** Adds what is there, or waits for the check that runs. Nothing back: it could not, and the box says why. */
  add: () => Promise<BotConnector | undefined>;
}

/**
 * Add a connector: a service Semper knows, or any other by its address, and a
 * token if it needs one. It sits inside other forms, so it is not one itself.
 */
export function AddConnector({ onDone, ref }: { onDone: (added?: BotConnector) => void; ref?: RefObject<AddingConnector | null> }) {
  const uid = useId();
  const field = (s: string) => `${uid}-${s}`;
  const add = useAddBotConnector();
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [token, setToken] = useState("");
  const known = knownAt(url);
  const needsToken = known?.how === "token";
  const takesToken = !known || needsToken;
  const ready = name.trim() !== "" && url.trim() !== "" && (!needsToken || token.trim() !== "") && !add.isPending;
  const nameAt = useRef<HTMLInputElement>(null);
  const urlAt = useRef<HTMLInputElement>(null);
  const tokenAt = useRef<HTMLInputElement>(null);
  const addAt = useRef<HTMLButtonElement>(null);
  const [picked, setPicked] = useState<KnownConnector>();
  // What is left to do comes next: the token, or only the click.
  useEffect(() => {
    if (picked) (picked.how === "token" ? tokenAt : addAt).current?.focus();
  }, [picked]);
  const pick = (k: KnownConnector) => {
    setName(k.name);
    setUrl(k.url);
    setToken(""); // it was for another address
    setPicked(k);
    setNeeds("");
    add.reset();
  };
  const [needs, setNeeds] = useState("");
  const going = useRef<Promise<BotConnector | undefined>>(undefined);
  const submit = (): Promise<BotConnector | undefined> => {
    if (going.current) return going.current;
    if (!ready) return Promise.resolve(undefined);
    going.current = add
      .mutateAsync({ name: name.trim(), url: url.trim(), token: takesToken ? token.trim() : "" })
      .then(
        (c) => {
          onDone(c);
          return c;
        },
        () => undefined, // the box shows why
      )
      .finally(() => {
        going.current = undefined;
        setToken(""); // it leaves the form either way: it is never kept here
      });
    return going.current;
  };
  useImperativeHandle(ref, () => ({
    empty: () => name.trim() === "" && url.trim() === "",
    add: () => {
      const [what, where] = name.trim() === "" ? ["a name", nameAt] : url.trim() === "" ? ["its address", urlAt] : needsToken && token.trim() === "" ? ["a token", tokenAt] : [];
      if (!what || going.current) return submit();
      setNeeds(`${name.trim() || "The connector"} is not added yet: it needs ${what}. Fill it in, or cancel the connector.`);
      where?.current?.focus();
      return Promise.resolve(undefined);
    },
  }));
  const type = (set: (v: string) => void) => (e: ChangeEvent<HTMLInputElement>) => {
    set(e.target.value);
    setNeeds("");
  };
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    e.stopPropagation();
    void submit();
  };
  return (
    <div className="deadline-form bot-conn-add" role="group" aria-label="Add a connector">
      <p className="deadline-form-title">Add a connector</p>
      <p className="field-note">Pick a service, or give the address of any other remote MCP server. Your bots use its tools.</p>
      <div className="bot-known" role="group" aria-label="Services">
        {KNOWN_CONNECTORS.map((k) => (
          <button key={k.url} type="button" className="known-chip" aria-pressed={known === k} onClick={() => pick(k)}>
            {k.name}
          </button>
        ))}
      </div>
      <div className="field">
        <label htmlFor={field("name")}>Name</label>
        <input ref={nameAt} id={field("name")} className="input" value={name} maxLength={60} placeholder="Tracker" onChange={type(setName)} onKeyDown={onKey} />
      </div>
      <div className="field">
        <label htmlFor={field("url")}>Address</label>
        <input
          ref={urlAt}
          id={field("url")}
          className="input"
          type="url"
          inputMode="url"
          spellCheck={false}
          value={url}
          placeholder="https://mcp.example.com/mcp"
          onChange={type(setUrl)}
          onKeyDown={onKey}
        />
        {known ? (
          <p className="field-note" role="status">
            {knownLine(known)}
          </p>
        ) : null}
      </div>
      {takesToken ? (
        <div className="field">
          <label htmlFor={field("token")}>{needsToken ? "Token" : "Token (optional)"}</label>
          <input
            ref={tokenAt}
            id={field("token")}
            className="input"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={token}
            onChange={type(setToken)}
            onKeyDown={onKey}
          />
          <p className="field-note">{needsToken ? "" : "Leave it empty if the server asks you to sign in: you do that next. "}Semper keeps a token in your keychain and sends it only to this address.</p>
        </div>
      ) : null}
      {needs || add.error ? (
        <p className="field-error" role="alert">
          {needs || why(add.error)}
        </p>
      ) : null}
      <div className="deadline-form-actions">
        <button ref={addAt} type="button" className="button button-primary" disabled={!ready} onClick={() => void submit()}>
          {add.isPending ? "Checking" : "Add it"}
        </button>
        <button type="button" className="button button-quiet" onClick={() => onDone()}>
          Cancel
        </button>
      </div>
    </div>
  );
}

/** One connector a bot may use, in the form: a box to tick, its state, and what it asks about. */
export function ConnectorChoice({ c, on, onToggle }: { c: BotConnector; on: boolean; onToggle: () => void }) {
  return (
    <li className="bot-use">
      <label className="bot-use-pick">
        <input type="checkbox" checked={on} onChange={onToggle} />
        <span className="bot-use-name">{c.name}</span>
        {c.state === BotConnectorState.READY ? null : <ConnectorState c={c} />}
      </label>
      <div className="bot-use-more">
        <p className="field-note">{c.state === BotConnectorState.READY || c.tools.length > 0 ? toolsLine(c) : c.why || "Semper has not read its tools yet."}</p>
        {c.state === BotConnectorState.SIGNED_OUT ? <ConnectorSignIn c={c} /> : null}
      </div>
    </li>
  );
}

/** Rename a connector, or give it a new token. */
function EditConnector({ c, onDone }: { c: BotConnector; onDone: () => void }) {
  const uid = useId();
  const set = useSetBotConnector();
  const [name, setName] = useState(c.name);
  const [token, setToken] = useState("");
  const ready = name.trim() !== "" && (name.trim() !== c.name || token.trim() !== "") && !set.isPending;
  return (
    <form
      className="deadline-form"
      aria-label={`Edit ${c.name}`}
      onSubmit={(e) => {
        e.preventDefault();
        if (!ready) return;
        set.mutate(
          { connectorId: c.id, ...(name.trim() !== c.name ? { name: name.trim() } : {}), ...(token.trim() ? { token: token.trim(), check: true } : {}) },
          { onSettled: () => setToken(""), onSuccess: onDone },
        );
      }}
    >
      <p className="deadline-form-title">Edit {c.name}</p>
      <div className="field">
        <label htmlFor={`${uid}-name`}>Name</label>
        <input id={`${uid}-name`} className="input" value={name} maxLength={60} autoFocus onChange={(e) => setName(e.target.value)} />
      </div>
      <div className="field">
        <label htmlFor={`${uid}-token`}>New token</label>
        <input id={`${uid}-token`} className="input" type="password" autoComplete="off" spellCheck={false} value={token} onChange={(e) => setToken(e.target.value)} />
        <p className="field-note">Leave it empty to keep how it signs in now.</p>
      </div>
      {set.error ? (
        <p className="field-error" role="alert">
          {why(set.error)}
        </p>
      ) : null}
      <div className="deadline-form-actions">
        <button type="submit" className="button button-primary" disabled={!ready}>
          {set.isPending ? "Saving" : "Save"}
        </button>
        <button type="button" className="button button-quiet" onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  );
}

/** A connector in Settings: its state, its tools and which ask first, and what the person can do about it. */
export function ConnectorCard({ c, bots }: { c: BotConnector; bots: readonly SemperBot[] }) {
  const [mode, setMode] = useState<"" | "edit" | "remove">("");
  const set = useSetBotConnector();
  const remove = useRemoveBotConnector();
  const users = usedBy(c.id, bots);
  if (mode === "edit") return <EditConnector c={c} onDone={() => setMode("")} />;
  return (
    <div className="routine" role="group" aria-label={c.name}>
      <div className="routine-head">
        <p className="routine-name">{c.name}</p>
        <p className="routine-state">
          <ConnectorState c={c} />
        </p>
      </div>
      <p className="routine-when">
        {connectorHost(c.url)}. {users.length > 0 ? `Used by ${andList(users)}.` : "No bot uses it."}
      </p>
      {c.why && c.state !== BotConnectorState.READY ? <p className="routine-desc">{c.why}</p> : null}
      {c.tools.length > 0 ? (
        <details className="routine-prompt">
          <summary>{toolsLine(c)}</summary>
          <ul className="bot-tools" aria-label={`${c.name}'s tools`}>
            {c.tools.map((t) => (
              <li key={t.name}>
                <span>{t.title}</span>
                <span className="field-note">{asksFirst(c, t.reads) ? "asks first" : "only reads"}</span>
              </li>
            ))}
          </ul>
        </details>
      ) : null}
      <label className="bot-use-pick">
        <input type="checkbox" checked={c.askAll} disabled={set.isPending} onChange={(e) => set.mutate({ connectorId: c.id, askAll: e.target.checked })} />
        Ask me before every tool, also those that only read
      </label>
      {set.error ? (
        <p className="field-error" role="alert">
          {why(set.error)}
        </p>
      ) : null}
      {mode === "remove" ? (
        <div className="deadline-confirm">
          <p>
            Remove {c.name}? Semper forgets its token.{users.length > 0 ? ` ${andList(users)} can no longer use it.` : ""}
          </p>
          {remove.error ? <p className="field-error">{why(remove.error)}</p> : null}
          <div className="deadline-actions">
            <button type="button" className="button" disabled={remove.isPending} onClick={() => remove.mutate(c.id)}>
              Remove it
            </button>
            <button type="button" className="button button-quiet" onClick={() => setMode("")}>
              Keep it
            </button>
          </div>
        </div>
      ) : (
        <div className="deadline-actions">
          {c.state === BotConnectorState.SIGNED_OUT || (c.auth === "oauth" && c.state === BotConnectorState.FAILED) ? <ConnectorSignIn c={c} /> : null}
          <button type="button" className="button button-quiet" disabled={set.isPending} onClick={() => set.mutate({ connectorId: c.id, check: true })}>
            {set.isPending && set.variables?.check ? "Checking" : "Check again"}
          </button>
          <button type="button" className="button button-quiet" onClick={() => setMode("edit")}>
            Edit
          </button>
          <button type="button" className="button button-quiet" onClick={() => setMode("remove")}>
            Remove
          </button>
        </div>
      )}
    </div>
  );
}
