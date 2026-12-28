// An email draft as it stands on screen: the provider's
// draft, with the fields you changed. Pure. The daemon checks the same rules
// again before anything is sent.
import type { MessageInitShape } from "@bufbuild/protobuf";
import type { Draft, DraftEditSchema } from "../gen/semper/v1/semper_pb";

/** The fields of an email you can change. To and Cc are text, addresses split by commas. */
export type EmailField = "from" | "to" | "cc" | "subject" | "body";

export type OnScreen = Record<EmailField, string>;

/** Your changes to one draft, and the draft's version when you made them. */
export interface DraftEdits {
  hash: string;
  fields: Partial<OnScreen>;
}

const LOCAL_BAD = /[\s\p{White_Space}\p{Cc}\p{Cs}\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069@]/u;
const LABEL = /^[\p{L}\p{Nd}\u3007](?:(?:[\p{L}\p{M}\p{Nd}\u3007\u00b7\u0375\u05f3\u05f4\u30fb-]|\u200c|\u200d)*[\p{L}\p{M}\p{Nd}\u3007])?$/u;
const LETTER_END = /^(?:\p{L}\p{M}*){2,}$/u;
const PUNYCODE_END = /^xn--[a-z0-9-]*[a-z0-9]$/i;

/**
 * One plain email address, no name and no brackets: at most 254
 * characters, one @, a local part with no white space, control or direction
 * characters, a domain of two labels or more ending in two letters or more.
 */
export function isEmailAddress(s: string): boolean {
  if (s.length > 254) return false;
  const parts = s.split("@");
  if (parts.length !== 2) return false;
  const [local = "", domain = ""] = parts;
  if (local === "" || LOCAL_BAD.test(local)) return false;
  const labels = domain.split(".");
  const end = labels.at(-1) ?? "";
  return labels.length >= 2 && labels.every((l) => LABEL.test(l)) && (LETTER_END.test(end.normalize("NFC")) || PUNYCODE_END.test(end));
}

/** Addresses typed in one field: split by commas, trimmed, the empty ones dropped. */
export function splitAddresses(text: string): string[] {
  return text
    .split(",")
    .map((a) => a.trim())
    .filter((a) => a !== "");
}

/** The draft's own fields, as they show before you change anything. */
function drafted(d: Draft): OnScreen {
  return { from: d.from, to: d.to.join(", "), cc: d.cc.join(", "), subject: d.subject, body: d.body };
}

/** The email as it stands on screen. */
export function onScreen(d: Draft, edits: DraftEdits | undefined): OnScreen {
  return { ...drafted(d), ...edits?.fields };
}

/** True when a field on screen differs from the draft. Changing it back makes it the draft again. */
export function isEdited(d: Draft, edits: DraftEdits | undefined): boolean {
  if (!edits) return false;
  const own = drafted(d);
  return (Object.keys(edits.fields) as EmailField[]).some((k) => edits.fields[k] !== undefined && edits.fields[k] !== own[k]);
}

/** What Send carries for an edited email: every field as it stands (AnswerAskRequest.draft). */
export function editOf(d: Draft, edits: DraftEdits | undefined): MessageInitShape<typeof DraftEditSchema> {
  const e = onScreen(d, edits);
  return { from: e.from, to: splitAddresses(e.to), cc: splitAddresses(e.cc), subject: e.subject, body: e.body };
}

/** Why an edited email cannot go yet, in one sentence; "" when it can, or when you changed nothing. */
export function draftProblem(d: Draft, edits: DraftEdits | undefined): string {
  return isEdited(d, edits) ? sendProblem(editOf(d, edits)) : "";
}

/** Why an email cannot go as it stands, in one sentence, as the daemon says it; "" when it can. */
export function sendProblem(e: { to?: string[]; cc?: string[]; body?: string }): string {
  const to = e.to ?? [];
  const bad = [...to, ...(e.cc ?? [])].find((a) => !isEmailAddress(a));
  if (bad !== undefined) return `"${bad}" is not an email address.`;
  if (to.length === 0) return "Add at least one address in To.";
  if ((e.body ?? "").trim() === "") return "Write something in the message.";
  return "";
}
