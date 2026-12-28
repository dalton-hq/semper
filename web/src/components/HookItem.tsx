// What a hook's Inbox item shows while matches wait (DECISIONS 218): each
// match with the exact text the agent would get, and Send or Drop. The click
// sends what was shown, and nothing else.
import { ConnectError } from "@connectrpc/connect";
import { HookDecision, HookKind, type HookEvent } from "../gen/semper/v1/semper_pb";
import { useDecideHookEvents, useHookEvents } from "../lib/data";
import { eventWaits } from "../lib/hooks";

function line(e: HookEvent): string {
  if (e.kind === HookKind.WEBHOOK) return e.subject || "A delivery";
  return [e.from, e.subject].filter(Boolean).join(": ") || "An email";
}

export function HookWaiting({ hookId, eventIds, botName }: { hookId: string; eventIds: readonly string[]; botName: string }) {
  const events = useHookEvents(hookId);
  const decide = useDecideHookEvents();
  const ids = new Set(eventIds);
  const shown = (events.data ?? []).filter((e) => ids.has(e.id) && eventWaits(e));
  if (events.isPending) return <p className="inbox-how">Reading what it would send.</p>;
  if (events.isError) return <p className="field-error">{ConnectError.from(events.error).rawMessage}</p>;
  if (shown.length === 0) return null;
  const one = shown.length === 1;
  const go = (decision: HookDecision) => decide.mutate({ hookId, eventIds: shown.map((e) => e.id), decision });
  return (
    <div className="hook-waiting">
      {shown.map((e) => (
        <details key={e.id} className="routine-prompt" open={one}>
          <summary>
            {line(e)}
            {e.reason ? ` (${e.reason})` : ""}
          </summary>
          <p aria-label={`What ${botName} gets`}>{e.text || "Semper could not show this one's text."}</p>
        </details>
      ))}
      {decide.error ? (
        <p className="field-error" role="alert">
          {ConnectError.from(decide.error).rawMessage}
        </p>
      ) : null}
      <div className="deadline-actions">
        <button type="button" className="button" disabled={decide.isPending} onClick={() => go(HookDecision.SEND)}>
          {one ? `Send it to ${botName}` : `Send all ${shown.length} to ${botName}`}
        </button>
        <button type="button" className="button button-quiet" disabled={decide.isPending} onClick={() => go(HookDecision.DROP)}>
          {one ? "Drop it" : "Drop them"}
        </button>
      </div>
    </div>
  );
}
