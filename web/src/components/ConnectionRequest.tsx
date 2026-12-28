// A platform asking to connect (DECISIONS 283, 310): one needs-you item, the
// same in the Inbox and in the platform's setup sheet. Semper's page waits and
// shows a word; the person picks it here among others, then clicks Allow, or
// Deny. Nothing is picked for them, and nothing allows it on its own
// (DECISIONS 008).
import { useId, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import type { ConnectionRequest, ExpiredConnectionRequest } from "../gen/semper/v1/semper_pb";
import { ranOutWords, requestBack, requestExpires, requestWords } from "../lib/connectionRequests";
import { connectorSettings } from "../lib/connector";
import { useAllowConnection, useDenyConnection } from "../lib/data";
import { LIGHT_WORDS } from "../lib/lights";
import { useShell } from "../lib/shell";
import { LightShape } from "./Light";

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

/** The item's inside: its light, what asks, the words to pick from, and Allow and Deny. */
function RequestBody({ r, now }: { r: ConnectionRequest; now: Date }) {
  const allow = useAllowConnection();
  const deny = useDenyConnection();
  const w = requestWords(r);
  const name = useId();
  const [word, setWord] = useState("");
  const picked = r.words.includes(word) ? word : ""; // a page that ended takes its word along
  const busy = allow.isPending || deny.isPending;
  const failed = allow.isError ? allow.error : deny.isError ? deny.error : undefined;
  return (
    <>
      <div className="inbox-item">
        <span className="light-slot">
          <LightShape state="needs" />
        </span>
        <span className="inbox-agent">
          {r.name}
          <span className="sr-only">, {LIGHT_WORDS.needs}</span>
        </span>
        <span className="inbox-waited num">{requestExpires(r, now)}</span>
        <span className="inbox-what">{w.title}</span>
        <span className="inbox-how">{w.lead}</span>
      </div>
      <div className="inbox-ask">
        <fieldset className="word-pick" disabled={busy}>
          <legend className="sr-only">The word the page shows</legend>
          {r.words.map((v) => (
            <label key={v}>
              <input type="radio" name={name} value={v} checked={picked === v} onChange={() => setWord(v)} />
              {v}
            </label>
          ))}
        </fieldset>
        <p className="settings-note">{requestBack(r)}</p>
        <div className="ask-foot">
          <button type="button" className="button button-primary" disabled={busy || !picked} onClick={() => allow.mutate({ provider: r.provider, word: picked })}>
            {allow.isPending ? "Allowing" : "Allow"}
          </button>
          <button type="button" className="text-action" disabled={busy} onClick={() => deny.mutate(r.provider)}>
            {deny.isPending ? "Denying" : "Deny"}
          </button>
        </div>
        {failed ? (
          <p className="conn-error" role="alert">
            {reason(failed) || "Semper could not do that. Try again."}
          </p>
        ) : null}
      </div>
    </>
  );
}

/** The Inbox's item: a card like every needs-you item. */
export function ConnectionRequestItem({ r, now }: { r: ConnectionRequest; now: Date }) {
  return (
    <li className="inbox-card" data-aside data-request={r.provider}>
      <RequestBody r={r} now={now} />
    </li>
  );
}

/**
 * A request that ran out before the person allowed it (DECISIONS 330), or an
 * app that called a platform that is off (358): a quiet line that says why
 * nothing connected and how to ask again. Nothing waits on it, so it is not
 * counted, and nothing here allows anything.
 */
export function RanOutItem({ r, now }: { r: ExpiredConnectionRequest; now: Date }) {
  const dismiss = useDenyConnection();
  const shell = useShell();
  const w = ranOutWords(r, now);
  const place = r.platformOff ? undefined : connectorSettings(r.provider); // what is off is turned on here
  return (
    <li className="inbox-card" data-away={true}>
      <div className="inbox-item">
        <span className="light-slot">
          <LightShape state="quiet" />
        </span>
        <span className="inbox-agent">{w.title}</span>
        <span className="inbox-how">{w.lead}</span>
      </div>
      <div className="inbox-ask">
        <div className="ask-foot">
          {place ? (
            <a className="text-action text-action-strong" href={place.href} target="_blank" rel="noopener noreferrer">
              {place.label}
            </a>
          ) : (
            <button type="button" className="text-action text-action-strong" onClick={() => shell.openSettingsAt("connections", r.provider)}>
              Open the setup
            </button>
          )}
          <button type="button" className="text-action" disabled={dismiss.isPending} onClick={() => dismiss.mutate(r.provider)}>
            {dismiss.isPending ? "Dismissing" : "Dismiss"}
          </button>
        </div>
        {dismiss.isError ? (
          <p className="conn-error" role="alert">
            {reason(dismiss.error) || "Semper could not do that. Try again."}
          </p>
        ) : null}
      </div>
    </li>
  );
}

/** The setup sheet's card, in step 3. */
export function ConnectionRequestCard({ r, now }: { r: ConnectionRequest; now: Date }) {
  return (
    <div className="inbox-card" data-aside data-request={r.provider} role="group" aria-label={`${r.name} wants to connect`}>
      <RequestBody r={r} now={now} />
    </div>
  );
}
