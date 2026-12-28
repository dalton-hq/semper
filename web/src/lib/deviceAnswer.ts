// A paired phone signs each answer it sends (DECISIONS 223): the
// daemon checks the signature against the approval key the phone paired
// with, so an answer is bound to the ask's version the phone showed and to
// this one request. The bytes are the ones internal/devices.AnswerBytes
// builds; both sides check testdata/golden/devices/answer_bytes.txt.
import { create } from "@bufbuild/protobuf";
import { AskActionSchema, DeviceSignatureSchema, type AnswerAskRequest, type AskAction, type DeviceSignature } from "../gen/semper/v1/semper_pb";

/** What a phone signs: the answer as sent, and where it goes. */
export interface SignedAnswer {
  daemonId: string;
  deviceId: string;
  interruptId: string;
  /** The ask's version, as the phone showed it. */
  entryHash: string;
  action: AskAction;
  values: readonly string[];
  text: string;
  steps: readonly { values: readonly string[]; text: string }[];
  clientRequestId: string;
  signedAtMs: number;
}

const encoder = new TextEncoder();

/** The canonical bytes of an answer: a header line, then each field as its name, its length in bytes and its value. */
export function answerBytes(a: SignedAnswer): Uint8Array {
  const parts: string[] = ["semper-answer-v1\n"];
  const field = (name: string, v: string) => {
    parts.push(`${name} ${encoder.encode(v).length}\n${v}\n`);
  };
  const list = (name: string, vs: readonly string[]) => {
    field(name, String(vs.length));
    for (const v of vs) field(`${name}[]`, v);
  };
  field("daemon", a.daemonId);
  field("device", a.deviceId);
  field("interrupt", a.interruptId);
  field("entry", a.entryHash);
  field("action", actionName(a.action));
  list("values", a.values);
  field("text", a.text);
  field("steps", String(a.steps.length));
  for (const s of a.steps) {
    list("step.values", s.values);
    field("step.text", s.text);
  }
  field("request", a.clientRequestId);
  field("signed_at", String(Math.trunc(a.signedAtMs)));
  return encoder.encode(parts.join(""));
}

/** The proto name of an ask action, such as ASK_ACTION_APPROVE, as the daemon names it. */
export function actionName(action: AskAction): string {
  return AskActionSchema.value[action]?.name ?? String(action);
}

/**
 * Signs the bytes with the phone's approval key, behind Face ID or a
 * fingerprint: ECDSA P-256 with SHA-256, the signature in ASN.1 DER. It
 * rejects with an error named "SignCancelled" when the person cancels, and
 * with a sentence to show when it cannot sign.
 */
export type ApprovalSigner = (message: Uint8Array, prompt: string) => Promise<Uint8Array>;

/** Who signs: this phone, paired with that computer. */
export interface PhoneSigner {
  daemonId: string;
  deviceId: string;
  sign: ApprovalSigner;
}

/** What an AnswerAsk request carries that the signature covers. */
export type AnswerToSign = Pick<AnswerAskRequest, "interruptId" | "entryHash" | "action" | "text" | "clientRequestId"> & {
  values: readonly string[];
  steps: readonly { values: readonly string[]; text: string }[];
};

/** The answer a request carries, for signing. */
export function answerOf(req: AnswerToSign, signer: Omit<PhoneSigner, "sign">, signedAtMs: number): SignedAnswer {
  return {
    daemonId: signer.daemonId,
    deviceId: signer.deviceId,
    interruptId: req.interruptId,
    entryHash: req.entryHash,
    action: req.action,
    values: req.values,
    text: req.text,
    steps: req.steps.map((s) => ({ values: s.values, text: s.text })),
    clientRequestId: req.clientRequestId,
    signedAtMs,
  };
}

/** Signs an answer on this phone and returns what the request carries. */
export async function signAnswer(
  req: AnswerToSign,
  signer: PhoneSigner,
  prompt: string,
  now: Date,
): Promise<DeviceSignature> {
  const signedAtMs = now.getTime();
  const signature = await signer.sign(answerBytes(answerOf(req, signer, signedAtMs)), prompt);
  return create(DeviceSignatureSchema, { deviceId: signer.deviceId, signedAtMs: BigInt(signedAtMs), signature });
}

/** True when the person cancelled Face ID or the fingerprint: nothing to say, nothing was sent. */
export function signCancelled(e: unknown): boolean {
  return e instanceof Error && e.name === "SignCancelled";
}
