// What a yes would run or send, beyond the ask's own question. The person has
// to see it before they approve (DECISIONS 347).
import type { Ask, Detail } from "../gen/semper/v1/semper_pb";

/** The kinds that wait for a yes or a no to something the agent wants to do. */
const APPROVALS = new Set(["permission", "local-tool-permission", "auto-review-approval"]);

/** An ask's details that its question does not say already, each whole. */
export function unsaid(ask: Ask | undefined, question = ask?.prompt ?? ""): Detail[] {
  return (ask?.details ?? []).filter((d) => d.value !== question && `Run: ${d.value}` !== question);
}

/** The details an approval shows on its card; none for other asks, which have a form, a draft or options. */
export function approvalDetails(ask: Ask | undefined): Detail[] {
  return ask && APPROVALS.has(ask.kind) ? unsaid(ask) : [];
}
