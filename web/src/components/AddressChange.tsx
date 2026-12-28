// A platform's address changed (DECISIONS 287): Semper's Cloudflare tunnel
// started again with a new address while the platform still has the old one,
// so its agents cannot reach Semper. A needs-you card in the Inbox with the
// new address to copy, where to give it, the steps, and Dismiss. It goes by
// itself once the platform connects or calls with the new address.
import { ConnectError } from "@connectrpc/connect";
import type { ConnectorAddressChange } from "../gen/semper/v1/semper_pb";
import { addressChangePlace, addressChangeSteps, addressChangeWords, addressChangedWhen } from "../lib/addressChanges";
import { connectorAddLinks } from "../lib/connector";
import { useDismissAddressChange } from "../lib/data";
import { LIGHT_WORDS } from "../lib/lights";
import { toDate } from "../lib/proto";
import { useShell } from "../lib/shell";
import { LightShape } from "./Light";
import { CopyButton } from "./OfficialSetup";

function reason(e: unknown): string {
  if (e instanceof ConnectError) return e.rawMessage;
  if (e instanceof Error) return e.message;
  return "";
}

/** The Inbox's card: like every needs-you item. */
export function AddressChangeItem({ a, now }: { a: ConnectorAddressChange; now: Date }) {
  const dismiss = useDismissAddressChange();
  const shell = useShell();
  const w = addressChangeWords(a);
  const place = addressChangePlace(a.provider);
  const add = connectorAddLinks(a.provider, a.url);
  return (
    <li className="inbox-card" data-aside data-address-change={a.provider}>
      <div className="inbox-item">
        <span className="light-slot">
          <LightShape state="needs" />
        </span>
        <span className="inbox-agent">
          {a.name}
          <span className="sr-only">, {LIGHT_WORDS.needs}</span>
        </span>
        <span className="inbox-waited num">{addressChangedWhen(toDate(a.changedAt), now)}</span>
        <span className="inbox-what">{w.title}</span>
        <span className="inbox-how">{w.lead}</span>
      </div>
      <div className="inbox-ask">
        <p className="official-copy">
          <code>{a.url}</code>
        </p>
        <ol className="inbox-steps">
          {addressChangeSteps(a.provider).map((s) => (
            <li key={s}>{s}</li>
          ))}
        </ol>
        <div className="ask-foot">
          <CopyButton text={a.url} label="Copy the new address" />
          {add ? (
            <a className="text-action" href={add.own.href} target="_blank" rel="noopener noreferrer">
              {add.own.label}
            </a>
          ) : null}
          {place ? (
            <a className="text-action" href={place.href} target="_blank" rel="noopener noreferrer">
              {place.label}
            </a>
          ) : (
            <button type="button" className="text-action" onClick={() => shell.openSettingsAt("connections", a.provider)}>
              Open the setup
            </button>
          )}
          <button type="button" className="text-action" disabled={dismiss.isPending} onClick={() => dismiss.mutate(a)}>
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
