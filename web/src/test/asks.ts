// Asks of every kind the card knows, for tests. No platform in the demo makes
// these: tests put one in place of the night's own (demoData's `asks`).
import type { MessageInitShape } from "@bufbuild/protobuf";
import { AskAction, type AskSchema } from "../gen/semper/v1/semper_pb";

type AskInit = MessageInitShape<typeof AskSchema>;

/** inbox's item, and where its asks go. */
export const INBOX_ITEM = "demo-int-inbox-tool";
/** research's item. */
export const RESEARCH_ITEM = "demo-int-research-tool";
/** social's item. */
export const SOCIAL_ITEM = "demo-int-social-ask";

/** A reply to a customer, drafted and waiting for Send, with its signature as text. */
export const DRAFT_ASK: AskInit = {
  kind: "email_draft",
  entryId: "demo-inbox-9-e2",
  entryHash: "demo-inbox-9-e2-v1",
  prompt: "Re: Was the API down yesterday?",
  actions: [AskAction.SEND_DRAFT, AskAction.DISCARD, AskAction.CHANGE],
  details: [{ key: "to", value: "dana@example.com" }],
  draft: {
    platform: "email",
    from: "support@example.com",
    to: ["dana@example.com"],
    subject: "Re: Was the API down yesterday?",
    body: "Hi Dana,\n\nYes, and sorry about it. The API was down from 14:05 to 14:40 UTC while a database failover ran. No data was lost.\n\nWe are adding a second replica, so the next failover takes seconds, not minutes.\n\nThanks for your patience,",
    signature: "Sam Rivera\nSupport lead, Example Inc.\nsupport@example.com",
    inReplyTo: '"Was the API down yesterday?" from Dana Whitfield <dana@example.com>',
  },
};

/** An app the agent wants for this one time: Allow this time, or Skip (DECISIONS 076). */
export const CONNECT_ASK: AskInit = {
  kind: "connect",
  entryId: "demo-research-3-e2",
  entryHash: "demo-research-3-e2-v1",
  prompt: "Allow Slack",
  actions: [AskAction.APPROVE, AskAction.SKIP, AskAction.CHANGE],
  service: { id: "slack", name: "Slack", host: "slack.com" },
};

/** A choice whose agent takes your words as a new version (DECISIONS 167), with one option marked. */
export const CHANGE_ASK: AskInit = {
  kind: "choice",
  entryId: "demo-social-1-e2",
  entryHash: "demo-social-1-e2-v1",
  prompt: "Publish the weekly changelog post to the company page?",
  options: [
    { label: "Approve", value: "Approve", primary: true },
    { label: "Not now", value: "Not now" },
  ],
  actions: [AskAction.CHOOSE, AskAction.SKIP, AskAction.CHANGE],
  status: "open",
};
