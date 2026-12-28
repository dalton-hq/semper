// The confirm before turning a refused kind of call back on (DECISIONS 180):
// the same route, tried once more, after the person read why it stopped.
import { useId } from "react";
import { providerName } from "../lib/proto";
import { Dialog } from "./Dialog";

export function AllowAgainDialog({ provider, what, busy, error, onConfirm, onClose }: {
  provider: string;
  what: string;
  busy: boolean;
  error?: string;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const titleId = useId();
  const name = providerName(provider);
  return (
    <Dialog labelledBy={titleId} onClose={onClose} className="confirm-dialog">
      <h2 id={titleId} className="dialog-title" tabIndex={-1} data-autofocus>
        Turn {name}'s {what} back on?
      </h2>
      <p className="confirm-text">
        Semper will try the same way once more. If {name} refuses it again, Semper stops again.
      </p>
      {error ? (
        <p className="conn-error" role="alert">
          {error}
        </p>
      ) : null}
      <div className="dialog-actions">
        <button type="button" className="button button-quiet" onClick={onClose}>
          Keep it off
        </button>
        <button type="button" className="button" disabled={busy} onClick={onConfirm}>
          Turn back on
        </button>
      </div>
    </Dialog>
  );
}
