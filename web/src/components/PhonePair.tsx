import { useId, useState } from "react";
import { spacedCode } from "../lib/devices";
import { keyStoreNotice, type KeyStore, type PhoneLink, type SemperPhone } from "../lib/phone";
import { Light } from "./Light";

type Step = { step: "start" } | { step: "reaching" } | { step: "check"; code: string } | { step: "paired"; link: PhoneLink } | { step: "failed"; message: string };

function words(e: unknown): string {
  return e instanceof Error && e.message ? e.message : "The phone could not pair. Try again.";
}

/**
 * The phone app before it pairs (DECISIONS 222): scan the code in
 * Settings, Devices on the computer, or paste its link; then compare the check
 * code on both screens and click Pair on the computer.
 */
export function PhonePair({ phone, onPaired }: { phone: SemperPhone; onPaired: (link: PhoneLink) => void }) {
  const [state, setState] = useState<Step>({ step: "start" });
  const [pasted, setPasted] = useState("");
  const titleId = useId();
  const linkId = useId();

  const pair = async (link: string) => {
    setState({ step: "reaching" });
    try {
      const done = await phone.pair(link.trim(), (code) => setState({ step: "check", code }));
      setState({ step: "paired", link: done });
      onPaired(done);
    } catch (e) {
      setState({ step: "failed", message: words(e) });
    }
  };

  const scan = async () => {
    let link: string | undefined;
    try {
      link = await phone.scan();
    } catch (e) {
      setState({ step: "failed", message: e instanceof Error && e.message ? e.message : "The camera did not open. Paste the link instead." });
      return;
    }
    if (link) await pair(link);
  };

  return (
    <main className="phone-pair" aria-labelledby={titleId}>
      <h1 className="first-run-title" id={titleId}>
        Pair with your computer
      </h1>
      {state.step === "start" || state.step === "failed" ? (
        <>
          <p className="settings-lead">
            {phone.canScan
              ? "On your computer, open Semper, then Settings, Devices, and click Pair a phone. Scan the code it shows."
              : "On your computer, open Semper, then Settings, Devices, and click Pair a phone, then Show the link instead. Paste that link below."}
          </p>
          {state.step === "failed" ? (
            <p className="conn-error" role="alert">
              {state.message}
            </p>
          ) : null}
          {phone.canScan ? (
            <div className="conn-form-actions">
              <button type="button" className="button button-primary" onClick={() => void scan()}>
                Scan the code
              </button>
            </div>
          ) : null}
          <form
            className="conn-form"
            onSubmit={(e) => {
              e.preventDefault();
              if (pasted.trim()) void pair(pasted);
            }}
          >
            <label className="conn-field" htmlFor={linkId}>
              {phone.canScan ? "Or paste the link the computer shows" : "Paste the link the computer shows"}
            </label>
            <input id={linkId} className="conn-input" value={pasted} onChange={(e) => setPasted(e.target.value)} autoComplete="off" spellCheck={false} />
            <div className="conn-form-actions">
              <button type="submit" className={phone.canScan ? "button" : "button button-primary"} disabled={!pasted.trim()}>
                Pair
              </button>
            </div>
          </form>
          {phone.canApprove ? (
            <KeyStoreLine keyStore={phone.keyStore} />
          ) : (
            <p className="settings-note">Set up Face ID or a fingerprint first if you want to answer asks from this phone. Without one it can read and send only.</p>
          )}
        </>
      ) : state.step === "reaching" ? (
        <p className="settings-lead" role="status">
          Reaching your computer...
        </p>
      ) : state.step === "check" ? (
        <div role="group" aria-label="Check code">
          <p className="pair-code num" aria-label={`Check code ${state.code.split("").join(" ")}`}>
            {spacedCode(state.code)}
          </p>
          <p className="settings-lead">Check that your computer shows this same code, then click Pair there.</p>
        </div>
      ) : (
        <p className="settings-lead" role="status">
          Paired with {state.link.computer}.
        </p>
      )}
    </main>
  );
}

/**
 * The degraded light when a phone's approval key is not in a separate chip
 * (DECISIONS 242, 271); nothing when it is. On the phone it speaks of "This
 * phone"; on the computer's list, of the phone named.
 */
export function KeyStoreLine({ keyStore, who, label = "This phone's approval key" }: { keyStore: KeyStore | undefined; who?: string; label?: string }) {
  const notice = keyStoreNotice(keyStore, who);
  if (!notice) return null;
  return (
    <p className="settings-note" role="status" aria-label={label}>
      <Light state="failed" label="Degraded" /> <span>{notice}</span>
    </p>
  );
}
