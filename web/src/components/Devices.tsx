import { useId, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import type { Device, StartPairingResponse } from "../gen/semper/v1/semper_pb";
import { deviceKeyWords, deviceState, platformName, qrPath, spacedCode, useDevices, usePairing, useRevokeDevice } from "../lib/devices";
import { useNow } from "../lib/now";
import { PhoneGlyph } from "./Icons";
import { LightShape } from "./Light";
import { KeyStoreLine } from "./PhonePair";
import { asKeyStore, phoneBridge } from "../lib/phone";

/**
 * Settings, Devices (DECISIONS 222): pair a phone with a QR code and
 * a check code, see the paired ones, unpair one. A phone reaches this computer
 * over the home network or the tailnet, never through a server of Dalton's.
 */
export function Devices() {
  const list = useDevices();
  const { pairing, start, confirm, cancel, reset } = usePairing();
  const paired = (list.data?.devices ?? []).filter((d) => !d.revokedAt);
  // Asked from a paired phone: it pairs nothing and unpairs only itself.
  const here = list.data?.thisDeviceId ?? "";
  const titleId = useId();
  return (
    <>
      <p className="settings-lead">
        A paired phone opens your Inbox and answers asks, each answer signed on the phone by its own approval key. It reaches this computer over your
        home network or your tailnet only.
      </p>
      {here ? (
        <>
          <p className="settings-note">Pair another phone in Settings, Devices on your computer.</p>
          <KeyStoreLine keyStore={phoneBridge()?.keyStore} />
        </>
      ) : (
        <section className="settings-group" aria-labelledby={titleId}>
          <h4 id={titleId}>Pair a phone</h4>
          <PairingSteps pairing={pairing} onStart={() => void start()} onConfirm={() => void confirm()} onCancel={() => void cancel()} onDone={reset} />
        </section>
      )}
      {list.isError ? (
        <p className="conn-error" role="alert">
          {list.error instanceof ConnectError ? list.error.rawMessage : "Semper could not list the devices."}
        </p>
      ) : paired.length > 0 ? (
        <ul className="conn-list" aria-label="Paired devices">
          {paired.map((d) => (
            <DeviceRow key={d.id} device={d} here={here} />
          ))}
        </ul>
      ) : list.data ? (
        <p className="settings-note">No phone is paired yet.</p>
      ) : null}
    </>
  );
}

function PairingSteps({
  pairing,
  onStart,
  onConfirm,
  onCancel,
  onDone,
}: {
  pairing: ReturnType<typeof usePairing>["pairing"];
  onStart: () => void;
  onConfirm: () => void;
  onCancel: () => void;
  onDone: () => void;
}) {
  switch (pairing.step) {
    case "idle":
      return (
        <>
          {/* No phone app is in a store yet: say where it stands (DECISIONS 274). */}
          <p className="settings-line">
            Semper for phones is not in the App Store or Google Play yet. For now it is Android only, built from Semper's source. Once it is on your phone, show it a code from
            here.
          </p>
          <div className="conn-form-actions">
            <button type="button" className="button" onClick={onStart}>
              Pair a phone
            </button>
          </div>
        </>
      );
    case "starting":
      return <p className="settings-line">Opening the door for phones...</p>;
    case "waiting":
      return <Offer offer={pairing.offer} onCancel={onCancel} />;
    case "claimed":
    case "confirming":
      return (
        <div className="pair-check" role="group" aria-label="Check code">
          <p className="settings-line">
            {pairing.name} ({platformName(pairing.platform)}) asks to pair.
          </p>
          <p className="pair-code num" aria-label={`Check code ${pairing.code.split("").join(" ")}`}>
            {spacedCode(pairing.code)}
          </p>
          <p className="settings-note">Pair only if your phone shows this same code. If it does not, cancel: someone else scanned the code.</p>
          {pairing.canApprove ? (
            <KeyStoreLine keyStore={pairing.keyStore} label={`${pairing.name}'s approval key`} />
          ) : (
            <p className="settings-note">This phone has no Face ID or fingerprint set up, so it can read and send but cannot answer asks.</p>
          )}
          <div className="conn-form-actions">
            <button type="button" className="button button-primary" disabled={pairing.step === "confirming"} onClick={onConfirm}>
              {pairing.step === "confirming" ? "Pairing..." : "Pair"}
            </button>
            <button type="button" className="button button-quiet" onClick={onCancel}>
              Cancel
            </button>
          </div>
        </div>
      );
    case "paired":
      return (
        <>
          <p className="settings-line" role="status">
            Paired {pairing.device.name}.{" "}
            {pairing.device.canApprove ? "It can answer asks, each one signed on the phone." : "It can read and send, but cannot answer asks."}
          </p>
          <div className="conn-form-actions">
            <button type="button" className="button button-quiet" onClick={onDone}>
              Done
            </button>
          </div>
        </>
      );
    case "ended":
      return (
        <>
          <p className="conn-error" role="alert">
            {pairing.message}
          </p>
          <div className="conn-form-actions">
            <button type="button" className="button" onClick={onStart}>
              Start again
            </button>
          </div>
        </>
      );
  }
}

function Offer({ offer, onCancel }: { offer: StartPairingResponse; onCancel: () => void }) {
  const [showLink, setShowLink] = useState(false);
  const expires = offer.expiresAt ? new Date(Number(offer.expiresAt.seconds) * 1000) : undefined;
  const until = expires ? expires.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" }) : "";
  const size = offer.qrSize;
  return (
    <div className="pair-offer">
      <svg
        className="pair-qr"
        role="img"
        aria-label="Pairing code: scan it with the Semper app on your phone"
        viewBox={`-2 -2 ${size + 4} ${size + 4}`}
        shapeRendering="crispEdges"
      >
        <rect className="pair-qr-quiet" x={-2} y={-2} width={size + 4} height={size + 4} />
        <path className="pair-qr-dark" d={qrPath(size, offer.qrModules)} />
      </svg>
      <div className="pair-offer-text">
        <p className="settings-line">Open Semper on your phone and scan this code.</p>
        <p className="settings-note">Semper for Android cannot scan yet: click Show the link instead and paste it there.</p>
        <p className="settings-note">
          It works once{until ? `, until ${until}` : ""}. Anyone who has it can ask to pair, so pair only the phone that shows the same check code.
        </p>
        {showLink ? (
          <p className="settings-note pair-link">{offer.link}</p>
        ) : (
          <button type="button" className="text-action" onClick={() => setShowLink(true)}>
            Show the link instead
          </button>
        )}
        <div className="conn-form-actions">
          <button type="button" className="button button-quiet" onClick={onCancel}>
            Cancel
          </button>
        </div>
      </div>
    </div>
  );
}

function DeviceRow({ device, here }: { device: Device; here: string }) {
  const now = useNow();
  const revoke = useRevokeDevice();
  const [asking, setAsking] = useState(false);
  const v = deviceState(device, now);
  const statusId = useId();
  const paired = device.pairedAt ? new Date(Number(device.pairedAt.seconds) * 1000) : undefined;
  const key = deviceKeyWords(device);
  return (
    <li className="conn" aria-label={device.name}>
      <span className="device-tile" aria-hidden="true">
        <PhoneGlyph />
      </span>
      <div className="conn-main">
        <p className="conn-name">
          {device.name}
          {device.id === here ? <span className="conn-line"> (this phone)</span> : null}
        </p>
        <p className="conn-status" id={statusId}>
          <span className="conn-state">
            <span className="light-slot">
              <LightShape state={v.light} />
            </span>
            {v.state}
          </span>
          <span className="conn-line">{v.line}</span>
        </p>
        <p className="conn-meta">
          {platformName(device.platform)}. {key.line}
          {paired ? ` Paired ${paired.toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" })}.` : ""}
        </p>
        {/* On the phone itself the line above the list says it already. */}
        {key.degraded && device.id !== here ? <KeyStoreLine keyStore={asKeyStore(device.keyStore)} who="It" label={`${device.name}'s approval key`} /> : null}
        {asking ? (
          <div className="conn-stop">
            <p className="conn-line">Unpair {device.name}? It loses its connection at once and must pair again to come back.</p>
            <div className="conn-form-actions">
              <button type="button" className="button" disabled={revoke.isPending} onClick={() => revoke.mutate(device.id)}>
                {revoke.isPending ? "Unpairing..." : "Unpair"}
              </button>
              <button type="button" className="button button-quiet" onClick={() => setAsking(false)}>
                Keep it
              </button>
            </div>
          </div>
        ) : null}
        {revoke.isError ? (
          <p className="conn-error" role="alert">
            {revoke.error instanceof ConnectError ? revoke.error.rawMessage : "Semper could not unpair it."}
          </p>
        ) : null}
      </div>
      {asking || (here !== "" && device.id !== here) ? null : (
        <button type="button" className="button" aria-describedby={statusId} onClick={() => setAsking(true)}>
          Unpair
        </button>
      )}
    </li>
  );
}
