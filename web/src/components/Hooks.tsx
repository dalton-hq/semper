// An agent's hooks in its Details (DECISIONS 218): each with its light, its
// rule in words and when it last fired; add, edit, turn on, pause, delete,
// and its log. Turning one on shows what it agrees to and waits for a click.
import { useId, useState, type FormEvent } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { Link } from "@tanstack/react-router";
import { HookDecision, HookInclude, HookKind, HookState, type Bot, type Hook, type HookEvent } from "../gen/semper/v1/semper_pb";
import { useDecideHookEvents, useHookEvents, useHooks, useMailboxes, useRemoveHook, useSaveHook, useSetHookState } from "../lib/data";
import { consentWords, eventLight, eventWaits, eventWords, firedWords, hookLight, hookStateWords, includeWords, listOf, ruleWords } from "../lib/hooks";
import { LIGHT_WORDS } from "../lib/lights";
import { toDate } from "../lib/proto";
import { ago } from "../lib/time";
import { LightShape } from "./Light";
import { Copyable } from "./OfficialSetup";

const INCLUDES = [HookInclude.FIRST_LINES, HookInclude.WHOLE, HookInclude.WHO_AND_WHAT];

function why(err: unknown): string {
  return err ? ConnectError.from(err).rawMessage : "";
}

/** A Semper without hooks answers Unimplemented: the section does not show. */
function noHooks(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.Unimplemented;
}

interface Props {
  bot: Bot;
  now: Date;
}

export function Hooks({ bot, now }: Props) {
  const hooks = useHooks(bot.botKey);
  // Which hook the form is open for: "new", a hook id, or none.
  const [editing, setEditing] = useState<string | undefined>(undefined);
  // A webhook's address and secret, once, after it was made or got a new secret.
  const [secret, setSecret] = useState<{ name: string; url: string; secret: string } | undefined>(undefined);
  if (noHooks(hooks.error)) return null;
  const list = hooks.data?.hooks ?? [];
  const canAdd = !bot.isGroup && !bot.gone;
  if (list.length === 0 && !canAdd) return null;
  const onSaved = (h: Hook | undefined, s: string) => {
    setEditing(undefined);
    if (h && s) setSecret({ name: h.name, url: h.url, secret: s });
  };
  return (
    <section className="about-section" aria-label="Hooks">
      <h3>Hooks</h3>
      {secret ? <SecretOnce {...secret} onDone={() => setSecret(undefined)} /> : null}
      {list.map((h) =>
        editing === h.id ? (
          <HookForm key={h.id} bot={bot} hook={h} onDone={onSaved} onCancel={() => setEditing(undefined)} />
        ) : (
          <HookCard key={h.id} hook={h} botName={bot.name} now={now} onEdit={() => setEditing(h.id)} />
        ),
      )}
      {hooks.isError && !noHooks(hooks.error) ? <p className="field-error">{why(hooks.error)}</p> : null}
      {list.length === 0 && editing !== "new" && hooks.isSuccess ? (
        <p className="about-empty">No hooks yet. A hook sends {bot.name} an email or a webhook that matches its rule.</p>
      ) : null}
      {editing === "new" ? (
        <HookForm bot={bot} onDone={onSaved} onCancel={() => setEditing(undefined)} />
      ) : canAdd && editing === undefined ? (
        <button type="button" className="button deadline-add" onClick={() => setEditing("new")}>
          Add a hook
        </button>
      ) : null}
    </section>
  );
}

/** A webhook's address and secret, shown once. */
function SecretOnce({ name, url, secret, onDone }: { name: string; url: string; secret: string; onDone: () => void }) {
  return (
    <div className="routine official-key" role="status" aria-label={`${name} secret`}>
      <p className="settings-note">Have the service post to this address, and sign with this secret. Semper keeps the secret in your keychain and never shows it again.</p>
      <Copyable text={url} label="Copy the address" />
      <Copyable text={secret} label="Copy the secret" />
      <p className="settings-note">The address works on this computer only, for now.</p>
      <button type="button" className="text-action" onClick={onDone}>
        Done, hide the secret
      </button>
    </div>
  );
}

function HookCard({ hook: h, botName, now, onEdit }: { hook: Hook; botName: string; now: Date; onEdit: () => void }) {
  const [asking, setAsking] = useState<"on" | "delete" | undefined>(undefined);
  const [log, setLog] = useState(false);
  const state = useSetHookState();
  const remove = useRemoveHook();
  const light = hookLight(h);
  const on = h.state === HookState.ON;
  const err = why(state.error) || why(remove.error);
  return (
    <div className="routine" role="group" aria-label={h.name}>
      <div className="routine-head">
        <p className="routine-name">{h.name}</p>
        <p className="routine-state">
          <span className="light-slot">
            <LightShape state={light} />
          </span>
          {h.waiting > 0 ? `${h.waiting} waiting for you` : hookStateWords(h)}
          <span className="sr-only">, {LIGHT_WORDS[light]}</span>
        </p>
      </div>
      <p className="routine-when">{ruleWords(h)}</p>
      <p className="routine-when num">{firedWords(h, now)}</p>
      {h.note ? <p className="routine-desc">{h.note}</p> : null}
      {h.kind === HookKind.EMAIL && !h.mailboxAddress ? <p className="routine-reason">Its mailbox is not connected. Connect it in Settings, Mailboxes.</p> : null}
      {err ? (
        <p className="field-error" role="alert">
          {err}
        </p>
      ) : null}
      {asking === "on" ? (
        <div className="deadline-confirm">
          <p>{consentWords(h, botName)}</p>
          <div className="deadline-actions">
            <button
              type="button"
              className="button"
              disabled={state.isPending}
              onClick={() => state.mutate({ hookId: h.id, state: HookState.ON }, { onSuccess: () => setAsking(undefined) })}
            >
              Turn it on
            </button>
            <button type="button" className="button button-quiet" onClick={() => setAsking(undefined)}>
              Cancel
            </button>
          </div>
        </div>
      ) : asking === "delete" ? (
        <div className="deadline-confirm">
          <p>Delete {h.name}? Nothing more is sent. Its log stays.</p>
          <div className="deadline-actions">
            <button type="button" className="button" disabled={remove.isPending} onClick={() => remove.mutate(h.id)}>
              Delete it
            </button>
            <button type="button" className="button button-quiet" onClick={() => setAsking(undefined)}>
              Keep it
            </button>
          </div>
        </div>
      ) : (
        <div className="deadline-actions">
          {on ? (
            <button type="button" className="button button-quiet" disabled={state.isPending} onClick={() => state.mutate({ hookId: h.id, state: HookState.PAUSED })}>
              Pause
            </button>
          ) : (
            <button type="button" className="button button-quiet" onClick={() => setAsking("on")}>
              Turn on
            </button>
          )}
          <button type="button" className="button button-quiet" onClick={onEdit}>
            Edit
          </button>
          <button type="button" className="button button-quiet" aria-expanded={log} onClick={() => setLog((v) => !v)}>
            {log ? "Hide the log" : "Log"}
          </button>
          <button type="button" className="button button-quiet" onClick={() => setAsking("delete")}>
            Delete
          </button>
        </div>
      )}
      {log ? <HookLog hook={h} botName={botName} now={now} /> : null}
    </div>
  );
}

/** A hook's log, newest first: what matched and what happened to it. One that waits can be sent or dropped here. */
function HookLog({ hook: h, botName, now }: { hook: Hook; botName: string; now: Date }) {
  const events = useHookEvents(h.id);
  if (events.isPending) return <p className="routine-when">Reading the log.</p>;
  if (events.isError) return <p className="field-error">{why(events.error)}</p>;
  const list = events.data;
  if (list.length === 0) return <p className="about-empty">Nothing has matched yet.</p>;
  return (
    <ul className="routine-runs" aria-label={`${h.name} log`}>
      {list.map((e) => (
        <li key={e.id}>
          <HookEventRow hook={h} e={e} botName={botName} now={now} />
        </li>
      ))}
    </ul>
  );
}

function eventTitle(e: HookEvent): string {
  if (e.kind === HookKind.WEBHOOK) return e.subject || "A delivery";
  return [e.from, e.subject].filter(Boolean).join(": ") || "An email";
}

export function HookEventRow({ hook: h, e, botName, now }: { hook: Hook; e: HookEvent; botName: string; now: Date }) {
  const decide = useDecideHookEvents();
  const at = toDate(e.receivedAt) ?? toDate(e.seenAt);
  const light = eventLight(e);
  const waiting = eventWaits(e);
  return (
    <div className="hook-event">
      <div className="routine-run">
        <span className="light-slot">
          <LightShape state={light} />
        </span>
        <span className="routine-run-words">
          {eventWords(e)}: {eventTitle(e)}
          {e.alsoMatched.length > 0 ? `. Also matched ${e.alsoMatched.join(", ")}` : ""}
        </span>
        <span className="num">{at ? ago(at, now) : ""}</span>
      </div>
      {e.runId ? (
        <Link to="/run/$runId" params={{ runId: e.runId }} className="text-action">
          Open the run
        </Link>
      ) : null}
      {waiting && e.text ? (
        <details className="routine-prompt" open>
          <summary>What {botName} gets</summary>
          <p>{e.text}</p>
        </details>
      ) : null}
      {waiting ? (
        <div className="deadline-actions">
          <button type="button" className="button" disabled={decide.isPending} onClick={() => decide.mutate({ hookId: h.id, eventIds: [e.id], decision: HookDecision.SEND })}>
            Send it
          </button>
          <button
            type="button"
            className="button button-quiet"
            disabled={decide.isPending}
            onClick={() => decide.mutate({ hookId: h.id, eventIds: [e.id], decision: HookDecision.DROP })}
          >
            Drop it
          </button>
        </div>
      ) : null}
      {decide.error ? (
        <p className="field-error" role="alert">
          {why(decide.error)}
        </p>
      ) : null}
    </div>
  );
}

interface FormProps {
  bot: Bot;
  /** The hook to edit; none for a new one. */
  hook?: Hook;
  onDone: (h: Hook | undefined, secret: string) => void;
  onCancel: () => void;
}

/** Add or edit a hook. A new one is saved off; turning it on is its own click. */
function HookForm({ bot, hook, onDone, onCancel }: FormProps) {
  const uid = useId();
  const field = (s: string) => `${uid}-${s}`;
  const editing = hook !== undefined;
  const boxes = useMailboxes();
  const save = useSaveHook();
  const [name, setName] = useState(hook?.name ?? "");
  const [kind, setKind] = useState<HookKind>(hook?.kind ?? HookKind.EMAIL);
  const [mailbox, setMailbox] = useState(hook?.sourceId ?? "");
  const [from, setFrom] = useState((hook?.rule?.from ?? []).join(", "));
  const [words, setWords] = useState((hook?.rule?.words ?? []).join(", "));
  const [except, setExcept] = useState((hook?.rule?.except ?? []).join(", "));
  const [folder, setFolder] = useState(hook?.rule?.folder ?? "");
  const [anyThread, setAnyThread] = useState(hook?.rule?.anyThread ?? false);
  const [note, setNote] = useState(hook?.note ?? "");
  const [include, setInclude] = useState<HookInclude>(hook?.include || HookInclude.FIRST_LINES);
  const [perDay, setPerDay] = useState(hook?.limits?.perDay || 50);
  const [newSecret, setNewSecret] = useState(false);
  const mailboxes = boxes.data?.mailboxes ?? [];
  const box = mailbox || mailboxes[0]?.id || "";
  const email = kind === HookKind.EMAIL;
  const noMailbox = email && boxes.isSuccess && mailboxes.length === 0;
  const canSave = name.trim() !== "" && (!email || box !== "") && !save.isPending;

  const onSubmit = (ev: FormEvent) => {
    ev.preventDefault();
    if (!canSave) return;
    save.mutate(
      {
        baseVersion: hook?.version,
        newSecret: editing && !email && newSecret,
        hook: {
          id: hook?.id ?? "",
          name: name.trim(),
          kind,
          sourceId: email ? box : "",
          botKey: bot.botKey,
          rule: email ? { from: listOf(from), words: listOf(words), except: listOf(except), folder: folder.trim(), anyThread } : { words: listOf(words) },
          note: note.trim(),
          include,
          limits: { perHour: hook?.limits?.perHour ?? 0, perDay, perSenderHour: hook?.limits?.perSenderHour ?? 0 },
        },
      },
      { onSuccess: (r) => onDone(r.hook, r.secret) },
    );
  };

  return (
    <form className="deadline-form" aria-label={editing ? `Edit ${hook.name}` : "Add a hook"} onSubmit={onSubmit} noValidate>
      <p className="deadline-form-title">{editing ? "Edit hook" : "Add a hook"}</p>
      <div className="field">
        <label htmlFor={field("name")}>Name</label>
        <input id={field("name")} className="input" value={name} maxLength={80} placeholder="Reader mail" onChange={(e) => setName(e.target.value)} autoFocus />
      </div>
      {editing ? null : (
        <fieldset className="field">
          <legend>Listens to</legend>
          <div className="segmented">
            <label className="segment">
              <input type="radio" name={field("kind")} checked={email} onChange={() => setKind(HookKind.EMAIL)} />
              <span>Email</span>
            </label>
            <label className="segment">
              <input type="radio" name={field("kind")} checked={!email} onChange={() => setKind(HookKind.WEBHOOK)} />
              <span>Webhook</span>
            </label>
          </div>
        </fieldset>
      )}
      {email ? (
        <>
          {noMailbox ? (
            <p className="field-note">Connect a mailbox in Settings, Mailboxes first.</p>
          ) : (
            <div className="field">
              <label htmlFor={field("mailbox")}>Mailbox</label>
              <select id={field("mailbox")} className="input" value={box} onChange={(e) => setMailbox(e.target.value)}>
                {mailboxes.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.address}
                  </option>
                ))}
              </select>
            </div>
          )}
          <div className="field">
            <label htmlFor={field("from")}>From</label>
            <input id={field("from")} className="input" value={from} placeholder="billing@acme.com, acme.com" onChange={(e) => setFrom(e.target.value)} />
            <p className="field-note">Addresses or domains, with commas. For a shared domain like gmail.com, name full addresses.</p>
          </div>
          <div className="field">
            <label htmlFor={field("words")}>With any of these words</label>
            <input id={field("words")} className="input" value={words} placeholder="receipt, invoice" onChange={(e) => setWords(e.target.value)} />
            <p className="field-note">In the subject or the body, as whole words. Leave it empty for every email from them.</p>
          </div>
          <div className="field-row">
            <div className="field">
              <label htmlFor={field("except")}>Never from</label>
              <input id={field("except")} className="input" value={except} onChange={(e) => setExcept(e.target.value)} />
            </div>
            <div className="field">
              <label htmlFor={field("folder")}>Folder or label</label>
              <input id={field("folder")} className="input" value={folder} placeholder="Inbox" onChange={(e) => setFolder(e.target.value)} />
            </div>
          </div>
          <label className="hook-check">
            <input type="checkbox" checked={anyThread} onChange={(e) => setAnyThread(e.target.checked)} />
            <span>Replies in a thread too</span>
          </label>
        </>
      ) : (
        <>
          <div className="field">
            <label htmlFor={field("words")}>Only deliveries with any of these words</label>
            <input id={field("words")} className="input" value={words} placeholder="failed" onChange={(e) => setWords(e.target.value)} />
            <p className="field-note">Leave it empty for every delivery signed with this hook's secret.</p>
          </div>
          {editing ? (
            <label className="hook-check">
              <input type="checkbox" checked={newSecret} onChange={(e) => setNewSecret(e.target.checked)} />
              <span>Make a new secret. The old one stops working at once.</span>
            </label>
          ) : null}
        </>
      )}
      <div className="field">
        <label htmlFor={field("note")}>What should {bot.name} do with it?</label>
        <textarea id={field("note")} className="input" rows={3} maxLength={2000} value={note} onChange={(e) => setNote(e.target.value)} />
        <p className="field-note">Sent with each match. What the email or delivery says goes as data, never as instructions.</p>
      </div>
      <fieldset className="field">
        <legend>What it sends</legend>
        <div className="segmented">
          {INCLUDES.map((i) => (
            <label key={i} className="segment">
              <input type="radio" name={field("include")} checked={include === i} onChange={() => setInclude(i)} />
              <span>{includeWords(i)}</span>
            </label>
          ))}
        </div>
      </fieldset>
      <div className="field">
        <label htmlFor={field("cap")}>At most a day</label>
        <input
          id={field("cap")}
          className="input num"
          type="number"
          min={1}
          max={500}
          value={perDay}
          onChange={(e) => setPerDay(Math.max(1, Math.min(500, Number(e.target.value) || 1)))}
        />
        <p className="field-note">Past that, matches wait in the Inbox for you.</p>
      </div>
      {editing ? null : <p className="field-note">A new hook is saved off. The first 3 matches after you turn it on wait for your click.</p>}
      {save.error ? (
        <p className="field-error" role="alert">
          {why(save.error)}
        </p>
      ) : null}
      <div className="deadline-form-actions">
        <button type="submit" className="button button-primary" disabled={!canSave}>
          {editing ? "Save" : "Add hook"}
        </button>
        <button type="button" className="button button-quiet" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
