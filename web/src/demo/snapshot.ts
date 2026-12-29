// A static demo night, built with the generated types: made-up agents on the
// platforms Semper works with, as the daemon would report them 9 s after the
// night starts, just after inbox starts its live run. The names and work are
// made up. Duties live only in Semper, so the two below (standup's notes,
// blog's daily post) are added here.
//
// It implements the generated client's methods the screens use, so they
// cannot tell it apart from the daemon (lib/data.tsx).
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { durationFromMs, durationMs, timestampDate, timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { DEMO_NO_MODEL, RULES_SEND_NOTHING } from "../lib/askModel";
import { demoAgentTokens, demoSearchThread } from "./thread";
import { withControl, type ControlCalls } from "./control";
import { keepGoingDemo } from "./keepGoing";

/** Why the demo pairs no phone. */
export const DEMO_NO_DEVICES = "The demo pairs no phone. Run semper serve to pair one with your Semper.";
import {
  AttachmentLimitsSchema,
  ListDevicesResponseSchema,
  GetAgentTokensRequestSchema,
  SearchThreadRequestSchema,
  type Attachment,
  ActionState,
  ActionStatusSchema,
  ActOnRoutineResponseSchema,
  RoutineAction,
  RoutineRunState,
  RoutineState,
  AnswerAskRequestSchema,
  AnswerAskResponseSchema,
  AskAction,
  DismissInterruptRequestSchema,
  DismissInterruptResponseSchema,
  SnoozeInterruptRequestSchema,
  SnoozeInterruptResponseSchema,
  AskSchema,
  BotHealth,
  BotSchema,
  ChatKind,
  ChatSchema,
  GroupMemberSchema,
  MemberState,
  NoteSchema,
  NoteScope,
  SuggestTargetsRequestSchema,
  SuggestTargetsResponseSchema,
  ConnectProviderResponseSchema,
  DisconnectProviderResponseSchema,
  DeleteDutyResponseSchema,
  DutyExpect,
  DutySchema,
  DutyWindowState,
  GetRunResponseSchema,
  GetSnapshotRequestSchema,
  GetProviderStatusResponseSchema,
  GetSnapshotResponseSchema,
  GetVersionStatusResponseSchema,
  GetServerInfoResponseSchema,
  GetOwnBotSetupResponseSchema,
  SetVersionCheckResponseSchema,
  CheckVersionResponseSchema,
  GetSiteIconsResponseSchema,
  SetSiteIconsResponseSchema,
  VersionStatusSchema,
  ListDutiesResponseSchema,
  AskSemperRequestSchema,
  AskSemperResponseSchema,
  AskSemperStreamRequestSchema,
  AskSemperStreamResponseSchema,
  FindInstalledAgentsResponseSchema,
  FindLocalModelsResponseSchema,
  GetAskModelResponseSchema,
  BatchSchema,
  ListBatchesRequestSchema,
  ListOutputsRequestSchema,
  ListBatchesResponseSchema,
  PreviewDutyScheduleResponseSchema,
  UpsertDutyRequestSchema,
  UpsertDutyResponseSchema,
  InterruptKind,
  InterruptSchema,
  InterruptState,
  ListRunsRequestSchema,
  ListChatsResponseSchema,
  ListRunsResponseSchema,
  MessageRole,
  MessageSchema,
  ToolStepSchema,
  ProviderHealth,
  ProviderStatusSchema,
  ReceiptSchema,
  ReceiptStatus,
  RetryProviderResponseSchema,
  RunSchema,
  RunSource,
  RunState,
  RunTrigger,
  TimeSource,
  ArtifactSchema,
  PreviewReceiptSkillResponseSchema,
  RateRunResponseSchema,
  RoutineSchema,
  StopRunResponseSchema,
  RunRating,
  Verb,
  SendPromptRequestSchema,
  SendPromptResponseSchema,
  SendState,
  SendStatusSchema,
  SetViewingResponseSchema,
  WatchEventsRequestSchema,
  WatchEventsResponseSchema,
  type AnswerAskResponse,
  type Bot,
  type Chat,
  type Duty,
  type GetRunResponse,
  type Interrupt,
  type Message,
  type ProviderStatus,
  type Routine,
  type Run,
  type SendPromptResponse,
  type SendStatus,
  type WatchEventsResponse,
} from "../gen/semper/v1/semper_pb";
import { holdsWords } from "../lib/chats";
import { checkDeadline, previewSchedule } from "../lib/cron";
import { sendProblem } from "../lib/email";
import type { SemperData } from "../lib/data";
import { groupsDemo } from "./groups";
import { favoritesDemo } from "./favorites";
import { updatesDemo } from "./updates";
import { notesDemo } from "./notes";
import { DEMO_LIMITS, demoFiles } from "./attachments";
import { providerName } from "../lib/proto";
import { demoSuggest } from "./route";
import { demoAsk } from "./ask";
import { demoOutputs, linksIn } from "./outputs";
import { connectorDemo } from "./connector";
import { connectorAgentsDemo } from "./connectorAgents";
import { SCOUT, isOfficialKey, officialDemo, scoutDemo } from "./official";
import { isReported } from "../lib/official";
import { SUGGEST_REPLIES, suggestReplyText, suggestionsDemo, type DemoTask } from "./suggestions";
import { hooksDemo } from "./hooks";
import { semperBotsDemo } from "./semperBots";
import { NOTE_HELD } from "../lib/official";
import { INSTALL_COMMAND } from "../lib/version";
import { demoUsage } from "./usage";

const S = 1_000;
const M = 60 * S;
const H = 60 * M;
const D = 24 * H;

/** The night's agents, and the platform each one runs on. */
const AGENTS = [
  { name: "muninn", on: "hermes", description: "Watches Linear and GitHub and keeps issues tidy." },
  { name: "inbox", on: "claude", description: "Sorts email and drafts replies." },
  { name: "triage", on: "claude", description: "Checks alerts every hour and files what matters." },
  { name: "research", on: "hermes", description: "Writes a weekly brief on reliability tooling." },
  { name: "blog", on: "claude", description: "Drafts posts and opens pull requests on the site." },
  { name: "standup", on: "claude-duet", description: "Posts the team notes in Slack before the 09:00 call." },
  { name: "social", on: "hermes", description: "Prepares and publishes posts on the company page." },
];

const PLATFORM = new Map(AGENTS.map((a) => [a.name, a.on]));

/** An agent's id on its platform: one that reports through the connector goes by its own short name. */
const botIdOf = (name: string) => (isReported(PLATFORM.get(name) ?? "") ? name : `demo-${name}`);
const key = (name: string) => `${PLATFORM.get(name)}:${botIdOf(name)}`;

/** social's question, as Hermes asks it: pick one, type your own answer, or skip. */
const SOCIAL_ASK: MessageInitShape<typeof AskSchema> = {
  kind: "choice",
  entryId: "demo-social-1-e2",
  entryHash: "demo-social-1-e2-v1",
  prompt: "Publish the weekly changelog post to the company page?",
  options: [
    { label: "Approve", value: "Approve" },
    { label: "Not now", value: "Not now" },
  ],
  allowCustom: true,
  actions: [AskAction.CHOOSE, AskAction.SKIP, AskAction.CUSTOM],
  status: "open",
};

/** standup waits for an approval in Claude Duet itself: Semper shows it and cannot answer it (DECISIONS 202). */
const STANDUP_ASK: MessageInitShape<typeof AskSchema> = {
  kind: "choice",
  entryId: "demo-standup-1-e3",
  entryHash: "demo-standup-1-e3-v1",
  prompt: "May I post the team notes in #team?",
  allowCustom: true,
  actions: [AskAction.CUSTOM],
  status: "open",
  details: [{ key: "in_app", value: "yes" }],
};

/** inbox wants to use a tool of its own to send a reply: allow it once, deny it, or say what to change. */
const INBOX_TOOL_ASK: MessageInitShape<typeof AskSchema> = {
  kind: "permission",
  entryId: "demo-inbox-9-e2",
  entryHash: "demo-inbox-9-e2-v1",
  prompt: "Use send_email",
  actions: [AskAction.APPROVE, AskAction.DENY, AskAction.CHANGE],
  details: [
    { key: "tool", value: "send_email" },
    { key: "input", value: '{"to":"dana@example.com","subject":"Re: Was the API down yesterday?","body":"Yes, from 14:05 to 14:40 UTC, while a database failover ran. No data was lost."}' },
  ],
};

/** triage asks before it runs one command. */
const TRIAGE_TOOL_ASK: MessageInitShape<typeof AskSchema> = {
  kind: "permission",
  entryId: "demo-triage-16-e2",
  entryHash: "demo-triage-16-e2-v1",
  prompt: "Run: rm -rf /var/cache/build/*",
  actions: [AskAction.APPROVE, AskAction.DENY, AskAction.CHANGE],
  details: [
    { key: "tool", value: "bash" },
    { key: "command", value: "rm -rf /var/cache/build/*" },
  ],
};

/** research asks before a command that leaves its computer: Hermes takes a yes or a no, and gives up after an hour. */
const RESEARCH_TOOL_ASK: MessageInitShape<typeof AskSchema> = {
  kind: "permission",
  entryId: "demo-research-3-e2",
  entryHash: "demo-research-3-e2-v1",
  prompt: "Run: ./post-to-slack.sh '#reliability' brief.md",
  actions: [AskAction.APPROVE, AskAction.DENY],
  details: [
    { key: "command", value: "./post-to-slack.sh '#reliability' brief.md" },
    { key: "why", value: "It sends a message outside this computer." },
    { key: "timeout", value: "Hermes denies it if nobody answers within 1 hour (approvals.timeout, as you told Semper)." },
  ],
};

interface Say {
  at: number; // ms from the scenario start
  role?: MessageRole;
  text: string;
  ask?: MessageInitShape<typeof AskSchema>;
}

interface Report {
  status: ReceiptStatus;
  summary: string;
  duty?: string;
  needs?: string;
  artifacts?: MessageInitShape<typeof ArtifactSchema>[];
}

interface Script {
  id: string;
  bot: string;
  trigger?: RunTrigger;
  says: Say[];
  report?: Report;
  /** Open runs: their state. Closed runs get theirs from the report. */
  open?: RunState;
}

/** research's brief: links inside sentences, a bare URL, and the brief itself, which is also a card. */
const BRIEF =
  "The brief is ready. Highlights:\n\n" +
  "- **Three** new tools for incident timelines: [Tempo 2.6](https://grafana.com/blog/tempo-2-6/), [incident.io Timelines](https://incident.io/changelog/timelines) and https://github.com/example/timeline-cli\n" +
  "- One changelog worth reading in full: [Kubernetes 1.35](https://kubernetes.io/blog/kubernetes-1-35/)\n" +
  "- Nothing urgent to act on\n\n" +
  "Sources: [the r/sre thread](https://www.reddit.com/r/sre/comments/demo/) and [Hacker News](https://news.ycombinator.com/item?id=4242).\n\n" +
  "[Weekly reliability tooling brief](https://docs.example.com/brief)";

/** muninn's triage report: eight GitHub issues and one Linear issue, by their titles. */
const issue = (url: string, title: string) => ({ kind: "issue", url, title });
const MUNINN_TRIAGED: Report = {
  status: ReceiptStatus.OK,
  summary: "Triaged 9 issues",
  artifacts: [
    issue("https://github.com/example/site/issues/201", "Build fails on Node 24"),
    issue("https://github.com/example/site/issues/203", "Dark mode loses the focus ring"),
    issue("https://linear.app/example/issue/SEM-44", "Retry the gateway once on a 502"),
    issue("https://github.com/example/site/issues/204", "RSS feed drops the last post"),
    issue("https://github.com/example/site/issues/207", "Search ignores accents"),
    issue("https://github.com/example/site/issues/208", "Footer links open twice"),
    issue("https://github.com/example/site/issues/210", "Sitemap lists drafts"),
    issue("https://github.com/example/site/issues/211", "Images miss their alt text"),
    issue("https://github.com/example/site/issues/213", "Old post URLs return 404"),
  ],
};

/** muninn's run without a report: its links are all it made. */
const MUNINN_LINKS =
  "Closed [#212](https://github.com/example/site/issues/212) as a duplicate and moved [SEM-41](https://linear.app/example/issue/SEM-41) to Done.\n\n" +
  "The one to keep: https://github.com/example/site/issues/198";


/** Plain Vite's quick group: the message sent to research and triage at once (DECISIONS 146). */
const QUICK_TEXT = "What broke this week? One line each.";
/** inbox's morning briefings: Gmail threads, linked with the words that say what each is (DECISIONS 152). */
const INBOX_BRIEF_1 =
  "**Morning briefing**\n\n" +
  "**Needs your reply**\n" +
  "1. **Northwind renewal:** Dana asked [whether Thursday 14:00 works](https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d901) for the call. Thursday is free from 13:00.\n" +
  "2. **Order form:** Priya [sent it signed](https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d902) and wants the invoice by Friday.\n\n" +
  "**New since yesterday**\n" +
  "- AWS: the [October invoice is ready](https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d903), $1,284.20.\n" +
  "- Figma: the [last payment did not go through](https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d904). The card on file expired.";
const INBOX_BRIEF_2 =
  "**Morning briefing**\n\n" +
  "- Dana's [Northwind renewal thread](https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d901) has no answer yet.\n" +
  "- Ben left [comments on the Q4 board deck](https://mail.google.com/mail/u/0/#inbox/18f3a1c0e4b7d905). Two are about hiring.";
/** muninn's daily hygiene: Linear issues and a pull request. */
const MUNINN_HYGIENE =
  "Daily hygiene: moved [SEM-52](https://linear.app/example/issue/SEM-52/pod-restarts-after-the-node-upgrade) to Done and asked Misha about " +
  "[SEM-57](https://linear.app/example/issue/SEM-57/scorer-looks-at-one-pod-twice). Its fix is [example/scorer#88](https://github.com/example/scorer/pull/88).";
/** social: posts worth answering, and a reply drafted for X. */
const SOCIAL_SCAN =
  "Two posts worth answering: [Grafana's Tempo 2.6 thread](https://x.com/grafana/status/1856000000000000001) and " +
  "[a post on on-call load](https://www.linkedin.com/posts/example_oncall-activity-7262000000000000001).\n\n" +
  "I drafted a reply for X: [open the draft on X](https://x.com/intent/post?text=Tempo%202.6%27s%20TraceQL%20metrics%20cut%20our%20triage%20time%20in%20half.%20Notes%20from%20a%20week%20of%20use)";
/** Every kind of link in one message (DECISIONS 195, 196). Fictional: example.com, example.org, a 555-01xx number. */
const INBOX_INVITE =
  "The invite for Maya is out: maya@example.com, tomorrow at 17:00 your time (10am ET, her pick), " +
  "45 minutes on [Google Meet](https://meet.google.com/abc-defg-hij). No answer from her yet. " +
  "[Open the event](https://calendar.google.com/calendar/u/0/r/eventedit/demo1)\n\n" +
  "If she would rather call: +1 (415) 555-0132. Her office is 100 Main Street, Springfield, IL 62701. " +
  "Her talks are on example.org, the slides on [Speaker Deck](https://speakerdeck.com/example) and the last one on [Vimeo](https://vimeo.com/123456).";
const SOCIAL_LAUNCH =
  "Our [launch post](https://www.linkedin.com/feed/update/urn:li:activity:7261000000000000002/) has 41 comments. " +
  "Three ask about pricing; the answers are in [the replies doc](https://docs.google.com/document/d/1demoReplies/edit).";

/** Older runs, a few days back, that made and linked things across tools (DECISIONS 152). */
function olderOutputs(): Script[] {
  return [
    {
      id: "demo-inbox-0a",
      bot: "inbox",
      says: [
        { at: -50 * H, text: "Read the inbox for the morning briefing." },
        { at: -50 * H + 2 * M, text: INBOX_BRIEF_2 },
      ],
    },
    {
      id: "demo-inbox-0b",
      bot: "inbox",
      says: [
        { at: -26 * H, text: "Read the inbox for the morning briefing." },
        { at: -26 * H + 2 * M, text: INBOX_BRIEF_1 },
      ],
    },
    {
      id: "demo-inbox-invite",
      bot: "inbox",
      says: [
        { at: -150 * M, text: "Sent Maya's invite." },
        { at: -148 * M, text: INBOX_INVITE },
      ],
    },
    {
      id: "demo-muninn-0",
      bot: "muninn",
      says: [
        { at: -28 * H, text: "Ran the daily Linear hygiene." },
        { at: -28 * H + M, text: MUNINN_HYGIENE },
      ],
    },
    {
      id: "demo-social-0a",
      bot: "social",
      says: [
        { at: -54 * H, text: "Checked how the launch post is doing." },
        { at: -54 * H + M, text: SOCIAL_LAUNCH },
      ],
    },
    {
      id: "demo-social-0b",
      bot: "social",
      says: [
        { at: -30 * H, text: "Looked for posts worth answering." },
        { at: -30 * H + 2 * M, text: SOCIAL_SCAN },
      ],
    },
    {
      id: "demo-research-0",
      bot: "research",
      says: [{ at: -3 * D, text: "Compared what five incident tools shipped this quarter." }],
      report: {
        status: ReceiptStatus.OK,
        summary: "Compared five incident tools",
        artifacts: [{ kind: "doc", url: "https://docs.google.com/document/d/1demoCompetitors/edit", title: "Incident tooling: who ships what" }],
      },
    },
    {
      id: "demo-standup-0",
      bot: "standup",
      says: [{ at: -27 * H, text: "Posted the notes in #team." }],
      report: {
        status: ReceiptStatus.OK,
        summary: "Posted the team notes",
        duty: "standup-notes",
        artifacts: [{ kind: "other", url: "https://example.slack.com/archives/C02TEAM/p1731400000000100", title: "Team notes for Friday" }],
      },
    },
  ];
}

/** The demo night as scripts, times relative to the scenario start (DESIGN 6, ARCHITECTURE 8.1). */
function scripts(everyAsk: boolean): Script[] {
  const out: Script[] = olderOutputs();
  // inbox: a routine every 2 hours.
  for (let k = 0; k < 8; k++) {
    const at = -15 * H + k * 2 * H;
    out.push({
      id: `demo-inbox-${k + 1}`,
      bot: "inbox",
      says: [
        { at, text: "Checking the inbox." },
        { at: at + 4 * M, text: "Labeled new mail and drafted replies." },
      ],
      report: {
        status: ReceiptStatus.OK,
        summary: "Labeled 6 emails and drafted 2 replies",
        duty: "inbox-sweep",
        artifacts: [{ kind: "email", url: "https://mail.example.com/drafts", title: "2 drafts" }],
      },
    });
  }
  // triage: every hour, one failure.
  for (let k = 0; k < 15; k++) {
    const at = -15 * H + 15 * M + k * H + 2 * M;
    const failed = k === 4;
    out.push({
      id: `demo-triage-${k + 1}`,
      bot: "triage",
      says: [{ at, text: failed ? "The alerts API timed out three times." : "No new alerts worth filing." }],
      report: failed
        ? { status: ReceiptStatus.FAILED, summary: "Could not read alerts: the API timed out" }
        : { status: ReceiptStatus.OK, summary: "Checked alerts, nothing new" },
    });
  }
  // research: two long runs.
  [-11 * H + 10 * M, -7 * H + 12 * M].forEach((at, i) => {
    out.push({
      id: `demo-research-${i + 1}`,
      bot: "research",
      says: [
        { at, text: "Reading this week's posts and changelogs." },
        {
          at: at + 35 * M,
          text: BRIEF,
        },
      ],
      report: {
        status: ReceiptStatus.OK,
        summary: "Wrote the weekly reliability tooling brief",
        artifacts: [{ kind: "doc", url: "https://docs.example.com/brief", title: "Weekly reliability tooling brief" }],
      },
    });
  });
  // blog: a post overnight and a pull request this morning.
  out.push({
    id: "demo-blog-1",
    bot: "blog",
    says: [{ at: -14 * H - 30 * M, text: "Scheduled the post." }],
    report: { status: ReceiptStatus.OK, summary: "Scheduled the OOMKilled post for 10:00", duty: "blog-daily" },
  });
  out.push({
    id: "demo-blog-2",
    bot: "blog",
    trigger: RunTrigger.USER,
    says: [
      { at: -40 * M, role: MessageRole.USER, text: "Write up the OOMKilled triage notes as a post." },
      { at: -38 * M, text: "Drafting it now." },
      { at: -28 * M, text: "Opened the pull request." },
    ],
    report: {
      status: ReceiptStatus.OK,
      summary: "Drafted a post on OOMKilled triage and opened a PR",
      duty: "blog-daily",
      artifacts: [{ kind: "github_pr", url: "https://github.com/example/site/pull/142", title: "OOMKilled triage" }],
    },
  });
  // muninn: many small runs, then a question. The last small one sends no
  // report, so its links are what it made (ARCHITECTURE 8.3).
  [-14 * H - 38 * M, -13 * H - 59 * M, -13 * H - 25 * M, -12 * H, -11 * H - 26 * M, -9 * H - 27 * M, -8 * H - 18 * M].forEach((at, i) => {
    out.push({
      id: `demo-muninn-${i + 1}`,
      bot: "muninn",
      says: [{ at, text: "Tidied the issue tracker." }],
      // The last one names what it triaged: cards that share a host fold into one (DECISIONS 170).
      report: i === 6 ? MUNINN_TRIAGED : { status: ReceiptStatus.OK, summary: `Triaged ${(i % 3) + 2} issues` },
    });
  });
  out.push({
    id: "demo-muninn-8",
    bot: "muninn",
    says: [
      { at: -5 * H - 53 * M, text: "Tidied the issue tracker." },
      { at: -5 * H - 52 * M, text: MUNINN_LINKS },
    ],
  });
  out.push({
    id: "demo-muninn-9",
    bot: "muninn",
    open: RunState.WAITING_HUMAN,
    says: [
      { at: -35 * M, text: "Found two Linear issues with the same stack trace." },
      { at: -33 * M, text: "I need a decision before I merge anything." },
    ],
    report: {
      status: ReceiptStatus.BLOCKED,
      summary: "Found two duplicate issues",
      needs: "Both report pod restarts after the 1.9 upgrade. Merge them?",
    },
  });
  // standup: drafted the notes, then waits for an approval in its own app.
  out.push({
    id: "demo-standup-1",
    bot: "standup",
    open: RunState.WAITING_HUMAN,
    says: [
      { at: -45 * M, text: "Read 14 Linear updates and 9 merged PRs since yesterday." },
      { at: -39 * M, text: "Notes are drafted. Posting to #team." },
      {
        at: -36 * M,
        text: STANDUP_ASK.prompt ?? "",
        ask: STANDUP_ASK,
      },
    ],
  });
  // social: a draft waiting for a yes.
  out.push({
    id: "demo-social-1",
    bot: "social",
    open: RunState.WAITING_HUMAN,
    says: [
      { at: -16 * M, text: "The weekly changelog post is drafted." },
      {
        at: -4 * M,
        role: MessageRole.APPROVAL,
        text: "Publish the weekly changelog post to the company page?",
        ask: SOCIAL_ASK,
      },
    ],
  });
  // Live, 8 s after the start: inbox starts on a customer's question.
  out.push({
    id: "demo-inbox-9",
    bot: "inbox",
    open: everyAsk ? RunState.WAITING_HUMAN : RunState.RUNNING,
    says: everyAsk
      ? [
          { at: 8 * S, text: "A customer asked about the outage. I drafted a reply." },
          { at: 8 * S + 500, role: MessageRole.APPROVAL, text: "Use send_email", ask: INBOX_TOOL_ASK },
        ]
      : [{ at: 8 * S, text: "A customer asked about the outage. I drafted a reply." }],
  });
  if (everyAsk) {
    out.push({
      id: "demo-research-3",
      bot: "research",
      open: RunState.WAITING_HUMAN,
      says: [
        { at: -21 * M, text: "I want to post the brief in #reliability." },
        { at: -20 * M, role: MessageRole.APPROVAL, text: RESEARCH_TOOL_ASK.prompt ?? "", ask: RESEARCH_TOOL_ASK },
      ],
    });
    out.push({
      id: "demo-triage-16",
      bot: "triage",
      open: RunState.WAITING_HUMAN,
      says: [
        { at: -12 * M, text: "Disk is at 96% on the build runner. I can clear the old build cache." },
        { at: -11 * M, role: MessageRole.APPROVAL, text: TRIAGE_TOOL_ASK.prompt ?? "", ask: TRIAGE_TOOL_ASK },
      ],
    });
    // A quick group (DECISIONS 146): one message sent to research and triage
    // from Semper; each answers in its own chat. The send log below ties them.
    for (const [name, answer] of [
      ["research", "Two incidents, both from memory limits on the worker pool."],
      ["triage", "Two pages, both for the worker pool running out of memory."],
    ] as const) {
      out.push({
        id: `demo-${name}-quick`,
        bot: name,
        trigger: RunTrigger.SEMPER,
        says: [
          { at: -2 * H, role: MessageRole.USER, text: QUICK_TEXT },
          { at: -2 * H + M, text: answer },
        ],
      });
    }
    // blog works on a long post: Stop can stop it.
    out.push({
      id: "demo-blog-3",
      bot: "blog",
      open: RunState.RUNNING,
      trigger: RunTrigger.USER,
      says: [
        { at: -6 * M, role: MessageRole.USER, text: "Write a longer follow-up on memory limits." },
        { at: -5 * M, text: "Reading the last month of incidents first. This one takes a while." },
      ],
    });
  }
  return out;
}

function closedState(r: Report | undefined): RunState {
  if (!r) return RunState.SETTLED;
  return r.status === ReceiptStatus.FAILED ? RunState.FAILED : RunState.SUCCEEDED;
}

interface Demo {
  bots: Bot[];
  runs: Run[];
  messages: Map<string, Message[]>;
  interrupts: Interrupt[];
  duties: Duty[];
  now: Date;
}

function build(now: Date, everyAsk = false): Demo {
  const start = now.getTime() - 9 * S;
  const t = (rel: number) => timestampFromDate(new Date(start + rel));

  const runs: Run[] = [];
  const messages = new Map<string, Message[]>();
  for (const s of scripts(everyAsk)) {
    const first = s.says[0];
    const last = s.says.at(-1);
    if (!first || !last) continue;
    const state = s.open ?? closedState(s.report);
    // A run with no report: the links in its bot messages are what it made (ARCHITECTURE 8.3).
    // Each keeps the words it was linked with as its title, once per address, as the daemon records it (DECISIONS 152).
    const found = s.says.filter((m) => (m.role ?? MessageRole.BOT) === MessageRole.BOT).flatMap((m) => linksIn(m.text));
    const artifacts = s.report?.artifacts ?? found.filter((l, i) => found.findIndex((o) => o.url === l.url) === i).map(({ url, title }) => ({ kind: "link", url, title }));
    const lastBotLine = s.says.find((m) => (m.role ?? MessageRole.BOT) === MessageRole.BOT)?.text ?? "";
    runs.push(
      create(RunSchema, {
        id: s.id,
        botKey: key(s.bot),
        state,
        source: s.report ? RunSource.RECEIPT : RunSource.INFERRED,
        trigger: s.trigger ?? RunTrigger.UNKNOWN,
        summary: s.report?.summary ?? lastBotLine,
        dutyId: s.report?.duty ?? "",
        openedAt: t(first.at),
        lastActivityAt: t(last.at),
        closedAt: s.open ? undefined : t(last.at),
        artifacts: artifacts.map((a, i) => ({ ...a, id: `${s.id}-a${i + 1}` })),
        receipt: s.report
          ? {
              v: 1,
              status: s.report.status,
              summary: s.report.summary,
              dutyId: s.report.duty ?? "",
              needs: s.report.needs ?? "",
              artifacts: artifacts.map((a, i) => ({ ...a, id: `${s.id}-a${i + 1}` })),
            }
          : undefined,
        messageCount: s.says.length,
      }),
    );
    messages.set(
      s.id,
      s.says.map((m, i) =>
        create(MessageSchema, {
          entryId: `${s.id}-e${i + 1}`,
          runId: s.id,
          role: m.role ?? MessageRole.BOT,
          text: m.text,
          at: t(m.at),
          atSource: TimeSource.ENTRY,
          ask: m.ask,
        }),
      ),
    );
  }

  // Duties live in Semper. standup missed today's window; blog met every window but one.
  const standupDue = start - 30 * M;
  const blogDue = start - 8 * M;
  const local = (ms: number) => new Date(ms);
  const daily = (due: number) => `${local(due).getMinutes()} ${local(due).getHours()} * * *`;
  const windows = (due: number, missedDaysAgo: number[], lastState: DutyWindowState, lastRun?: string) =>
    Array.from({ length: 20 }, (_, i) => {
      const daysAgo = 19 - i;
      const state = daysAgo === 0 ? lastState : missedDaysAgo.includes(daysAgo) ? DutyWindowState.MISSED : DutyWindowState.MET;
      return { dueAt: timestampFromDate(local(due - daysAgo * D)), state, runId: daysAgo === 0 ? (lastRun ?? "") : "" };
    });
  const nextDue = (due: number) => Array.from({ length: 5 }, (_, i) => timestampFromDate(local(due + (i + 1) * D)));
  const duties = [
    create(DutySchema, {
      id: "standup-notes",
      botKey: key("standup"),
      name: "Team notes in Slack",
      schedule: daily(standupDue),
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      grace: durationFromMs(15 * M),
      lookback: durationFromMs(12 * H),
      expect: DutyExpect.RECEIPT_OK,
      recentWindows: windows(standupDue, [8], DutyWindowState.MISSED),
      nextDue: nextDue(standupDue),
    }),
    create(DutySchema, {
      id: "blog-daily",
      botKey: key("blog"),
      name: "Daily post drafted",
      schedule: daily(blogDue),
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
      grace: durationFromMs(15 * M),
      lookback: durationFromMs(12 * H),
      expect: DutyExpect.RECEIPT_OK,
      recentWindows: windows(blogDue, [5], DutyWindowState.MET, "demo-blog-2"),
      nextDue: nextDue(blogDue),
    }),
  ];

  const interrupts = [
    create(InterruptSchema, {
      id: "demo-int-standup-ask",
      kind: InterruptKind.APPROVAL,
      state: InterruptState.OPEN,
      botKey: key("standup"),
      runId: "demo-standup-1",
      title: STANDUP_ASK.prompt ?? "",
      details: STANDUP_ASK.details,
      createdAt: t(-36 * M),
      resolvable: false,
      ask: STANDUP_ASK,
    }),
    create(InterruptSchema, {
      id: "demo-int-social-ask",
      kind: InterruptKind.APPROVAL,
      state: InterruptState.OPEN,
      botKey: key("social"),
      runId: "demo-social-1",
      title: "Publish the weekly changelog post to the company page?",
      createdAt: t(-4 * M),
      resolvable: false,
      ask: SOCIAL_ASK,
    }),
    create(InterruptSchema, {
      id: "demo-int-standup-missed",
      kind: InterruptKind.MISSED_DUTY,
      state: InterruptState.OPEN,
      botKey: key("standup"),
      dutyId: "standup-notes",
      title: "Team notes in Slack",
      createdAt: t(-15 * M),
      dutyDueAt: timestampFromDate(local(standupDue)),
      resolvable: false,
    }),
    create(InterruptSchema, {
      id: "demo-int-muninn-question",
      kind: InterruptKind.QUESTION,
      state: InterruptState.OPEN,
      botKey: key("muninn"),
      runId: "demo-muninn-9",
      title: "Both report pod restarts after the 1.9 upgrade. Merge them?",
      createdAt: t(-33 * M),
      resolvable: false,
    }),
  ];

  if (everyAsk) {
    const ask = (id: string, bot: string, runId: string, created: number, a: MessageInitShape<typeof AskSchema>, givesUpAfter = 0) =>
      create(InterruptSchema, {
        id,
        kind: InterruptKind.APPROVAL,
        state: InterruptState.OPEN,
        botKey: key(bot),
        runId,
        title: a.prompt ?? "",
        createdAt: t(created),
        details: a.details,
        deadlineAt: givesUpAfter ? t(created + givesUpAfter) : undefined,
        deadlineHard: givesUpAfter > 0,
        resolvable: true,
        ask: a,
      });
    interrupts.push(
      ask("demo-int-inbox-tool", "inbox", "demo-inbox-9", 8 * S + 500, INBOX_TOOL_ASK),
      ask("demo-int-research-tool", "research", "demo-research-3", -20 * M, RESEARCH_TOOL_ASK, H),
      ask("demo-int-triage-tool", "triage", "demo-triage-16", -11 * M, TRIAGE_TOOL_ASK),
    );
  }

  const health: Record<string, BotHealth> = {
    muninn: BotHealth.NEEDS_YOU,
    inbox: everyAsk ? BotHealth.NEEDS_YOU : BotHealth.WORKING,
    standup: BotHealth.NEEDS_YOU,
    social: BotHealth.NEEDS_YOU,
    ...(everyAsk ? { research: BotHealth.NEEDS_YOU, triage: BotHealth.NEEDS_YOU, blog: BotHealth.WORKING } : {}),
  };
  // Who is running a turn now: Stop can stop it.
  const running = new Set(everyAsk ? ["blog"] : ["inbox"]);
  const routines = demoRoutines(now);
  const bots = AGENTS.map((a) => {
    const mine = runs.filter((r) => r.botKey === key(a.name));
    const closed = mine.filter((r) => r.closedAt !== undefined);
    const lastActivity = mine.map((r) => r.lastActivityAt).sort((x, y) => (x && y ? timestampDate(y).getTime() - timestampDate(x).getTime() : 0))[0];
    return create(BotSchema, {
      botKey: key(a.name),
      provider: a.on,
      providerBotId: botIdOf(a.name),
      name: a.name,
      title: a.name,
      description: a.description,
      health: health[a.name] ?? BotHealth.IDLE,
      lastActivityAt: lastActivity,
      openRunId: mine.find((r) => r.closedAt === undefined)?.id ?? "",
      openInterrupts: interrupts.filter((i) => i.botKey === key(a.name)).length,
      running: running.has(a.name),
      routines: routines.get(key(a.name)) ?? [],
      // standup's earlier runs are older than the demo night; 17 of its last 20 reported back.
      receiptCompliance: a.name === "standup" ? 0.85 : closed.length === 0 ? -1 : closed.filter((r) => r.source === RunSource.RECEIPT).length / closed.length,
    });
  });

  if (everyAsk) {
    // Plain Vite also shows builder and Claude Desktop's task, with their routines (DECISIONS 089).
    const claude = claudeDemo(now);
    bots.push(...claude.bots);
    runs.push(...claude.runs);
    for (const [id, list] of claude.messages) messages.set(id, list);
    // And scout, an agent that reports to Semper in official mode (DECISIONS 175).
    const scout = scoutDemo(now);
    bots.push(...scout.bots);
    runs.push(...scout.runs);
    for (const [id, list] of scout.messages) messages.set(id, list);
    interrupts.push(...scout.interrupts);
    // And one on each platform that reports through the connector (DECISIONS 304).
    const reporting = connectorAgentsDemo(now);
    bots.push(...reporting.bots);
    runs.push(...reporting.runs);
    for (const [id, list] of reporting.messages) messages.set(id, list);
    interrupts.push(...reporting.interrupts);
  }

  return { bots, runs, messages, interrupts, duties, now };
}

/** Puts another ask in place of an item's own, in the item and in its message. */
function swapAsk(demo: Demo, id: string, init: MessageInitShape<typeof AskSchema>) {
  const ask = create(AskSchema, init);
  const it = demo.interrupts.find((i) => i.id === id);
  if (!it) throw new Error(`the demo has no item ${id}`);
  const was = it.ask?.entryId;
  const title = ask.prompt;
  demo.interrupts = demo.interrupts.map((i) => (i === it ? create(InterruptSchema, { ...i, title, details: ask.details, ask }) : i));
  const list = demo.messages.get(it.runId) ?? [];
  demo.messages.set(
    it.runId,
    list.map((m) => (m.ask && m.ask.entryId === was ? create(MessageSchema, { ...m, entryId: ask.entryId, text: title, ask }) : m)),
  );
}

/** Not now's default, like the daemon's. */
const NOT_NOW_DEMO_MS = H;

/**
 * The chats the runs are in (DECISIONS 334), newest activity first, each
 * called by its oldest run's words. The night's own agents are on Grok Bot,
 * which has one thread per agent, so it has none.
 */
function demoChats(runs: readonly Run[]): Chat[] {
  const by = new Map<string, Run[]>();
  for (const r of [...runs].sort(newestFirst)) if (r.chatId) by.set(`${r.botKey}#${r.chatId}`, [...(by.get(`${r.botKey}#${r.chatId}`) ?? []), r]);
  return [...by.values()].map((list) => {
    const [last, first] = [list[0]!, list.at(-1)!];
    return create(ChatSchema, {
      botKey: last.botKey,
      id: last.chatId,
      kind: ChatKind.CHAT,
      title: first.summary,
      openedAt: first.openedAt,
      lastActivityAt: last.lastActivityAt,
      runCount: list.length,
      lastRun: last,
      writable: true,
    });
  });
}

const newestFirst = (a: Run, b: Run) =>
  (b.openedAt ? timestampDate(b.openedAt).getTime() : 0) - (a.openedAt ? timestampDate(a.openedAt).getTime() : 0);

/** What each made-up agent says when you write to it, and the report that closes the run. */
const REPLIES: Record<string, { text: string; summary: string }> = {
  muninn: {
    text: "Done. I merged the two issues into one and linked the stack trace:\n\n- Kept the older issue, it has the logs\n- Closed the newer one as a duplicate",
    summary: "Merged the duplicate issues",
  },
  inbox: { text: "Got it. The reply is in your drafts for a last look before it goes out.", summary: "Updated the draft reply" },
  triage: { text: "Checked the alerts again. Nothing new since the last run.", summary: "Checked alerts on request" },
  research: { text: "Noted. I will add it to next week's brief.", summary: "Added a topic to the brief" },
  blog: { text: "On it. I will open a pull request when the draft is ready.", summary: "Started a new draft" },
  standup: { text: "Thanks. I will post the notes in **#team** once you approve the post.", summary: "Waiting to post the notes" },
  social: { text: "Got it. The post stays a draft until you approve it.", summary: "Kept the post as a draft" },
};

export interface DemoOptions {
  /** How long the made-up agent takes to answer. */
  replyDelayMs?: number;
  /** How long the send waits in the queue before it is accepted. */
  acceptDelayMs?: number;
  /** The clock for new messages. */
  clock?: () => Date;
  /** How long an answer to an ask waits before the agent takes it. */
  answerDeliverMs?: number;
  /** How long after that a read shows it answered. */
  answerConfirmMs?: number;
  /**
   * More asks to answer, a long run to stop, and an agent on every platform.
   * Plain Vite shows them; tests that pin the night's Inbox leave them out.
   */
  everyAsk?: boolean;
  /**
   * For tests: another ask in place of one of the night's, by the item's id.
   * No platform here asks for a draft, a sign-in or a connection, and the
   * card knows them all.
   */
  asks?: Record<string, MessageInitShape<typeof AskSchema>>;
  /** For tests: platforms that start off, with none of their agents, to set one up. */
  notConnected?: readonly string[];
  /** Bot keys starred at the start; plain Vite (everyAsk) stars blog. */
  favorites?: string[];
  /**
   * A made-up newer Semper is out (DECISIONS 157), so plain Vite shows the
   * Settings line and the sidebar's row. Otherwise the demo says, as the
   * daemon's does, that it does not check.
   */
  newerRelease?: boolean;
  /**
   * One made-up card that says Claude Duet's address changed (DECISIONS 287),
   * as the daemon's --scenario demo shows. Plain Vite shows it; tests that pin
   * the night's Inbox leave it out.
   */
  addressChange?: boolean;
}

/** The Run receipt skill as the daemon embeds it (internal/receipt/skill.md, DESIGN 6.2). */
export const DEMO_SKILL = [
  "# Run receipt",
  "",
  "At the end of every run, add a receipt as the last thing in your final message. A run is one piece of work: a scheduled routine, a task triggered by an event, or a request from a person.",
  "",
  "Write it as a fenced code block with the language `semper-receipt` and one line of JSON.",
  "",
].join("\n");

/** A routine as its platform lists it: Run now, and Pause or Resume (DECISIONS 089). */
function routine(id: string, name: string, schedule: string, on: boolean, next: Date | undefined, last: Date): Routine {
  return create(RoutineSchema, {
    id,
    name,
    scheduleNote: schedule,
    state: on ? RoutineState.ACTIVE : RoutineState.PAUSED,
    nextRunAt: on && next ? timestampFromDate(next) : undefined,
    lastRunAt: timestampFromDate(last),
    actions: routineActions(on),
  });
}

/** What Semper can do with a routine that is on, or paused. */
function routineActions(on: boolean): RoutineAction[] {
  return [RoutineAction.RUN_NOW, on ? RoutineAction.PAUSE : RoutineAction.RESUME];
}

/** The night's routines, by agent. */
function demoRoutines(now: Date): Map<string, Routine[]> {
  const at = (ms: number) => new Date(now.getTime() + ms);
  return new Map([
    [key("inbox"), [routine("auto-inbox-sweep", "Inbox sweep", "Every 2 hours", true, at(47 * M), at(-73 * M))]],
    [
      key("triage"),
      [
        routine("auto-alerts", "Hourly alert check", "Every hour, on the quarter hour", true, at(11 * M), at(-49 * M)),
        routine("auto-weekend", "Weekend digest", "Saturdays at 10:00", false, undefined, at(-6 * D)),
      ],
    ],
    [key("research"), [routine("auto-brief", "Weekly brief", "Mondays at 09:00", true, at(2 * D), at(-5 * D))]],
  ]);
}

/** A routine after Pause or Resume, as the provider's next read shows it. */
function afterRoutineAction(r: Routine, action: RoutineAction): Routine {
  if (action === RoutineAction.RUN_NOW) return r;
  const on = action === RoutineAction.RESUME;
  return create(RoutineSchema, { ...r, state: on ? RoutineState.ACTIVE : RoutineState.PAUSED, nextRunAt: on ? r.nextRunAt : undefined, actions: routineActions(on) });
}

/** The Claude agent with a nightly routine and the Claude Desktop task plain Vite shows (DECISIONS 086, 087). */
const CLAUDE_BUILDER = "claude:demo-builder";
const DESKTOP_TASK = "claude-desktop:demo-daily-review";

/**
 * builder, a Claude Managed Agents agent with a nightly deployment, working
 * on a research question you can Stop (DECISIONS 102), and daily-review, a
 * Claude Desktop local task Semper only reads. Their runs and statuses as the
 * daemon would show them.
 */
function claudeDemo(now: Date): { bots: Bot[]; runs: Run[]; messages: Map<string, Message[]> } {
  const ts = (ms: number) => timestampFromDate(new Date(now.getTime() + ms));
  const ran = -7 * H;
  const next = new Date(now);
  next.setUTCHours(2, 0, 0, 0);
  if (next <= now) next.setUTCDate(next.getUTCDate() + 1);
  const run = create(RunSchema, {
    id: "demo-builder-1",
    botKey: CLAUDE_BUILDER,
    state: RunState.SUCCEEDED,
    source: RunSource.INFERRED,
    trigger: RunTrigger.SCHEDULE,
    summary: "Nightly build passed: 214 tests, no failures.",
    openedAt: ts(ran),
    lastActivityAt: ts(ran + 4 * M),
    closedAt: ts(ran + 4 * M),
    messageCount: 8,
    // What its model requests counted, and the deployment that started it (DECISIONS 216, 217).
    usage: { inputTokens: 17600n, outputTokens: 830n, cacheReadTokens: 12288n },
    startedBy: { kind: "routine", id: "depl_demo_nightly", name: "Nightly build" },
  });
  // Its tool calls fold into one line under the divider (DECISIONS 215).
  const says: { role: MessageRole; text: string; at: number; steps?: MessageInitShape<typeof ToolStepSchema>[] }[] = [
    { role: MessageRole.USER, text: "Run the nightly build and post a summary.", at: ran },
    { role: MessageRole.SYSTEM, text: "Used read, allowed by your rule", at: ran + 8 * S, steps: [{ tool: "read", target: "package.json", callId: "t1" }] },
    { role: MessageRole.SYSTEM, text: "read finished", at: ran + 9 * S, steps: [{ tool: "read", callId: "t1", result: true }] },
    { role: MessageRole.SYSTEM, text: "Used bash, allowed by your rule", at: ran + 20 * S, steps: [{ tool: "bash", target: "npm ci && npm run build", callId: "t2" }] },
    { role: MessageRole.SYSTEM, text: "bash finished", at: ran + 3 * M, steps: [{ tool: "bash", callId: "t2", result: true }] },
    { role: MessageRole.SYSTEM, text: "Used bash, allowed by your rule", at: ran + 3 * M + 4 * S, steps: [{ tool: "bash", target: "git log --oneline -3", callId: "t3" }] },
    { role: MessageRole.SYSTEM, text: "bash finished", at: ran + 3 * M + 5 * S, steps: [{ tool: "bash", callId: "t3", result: true }] },
    { role: MessageRole.BOT, text: "Nightly build passed: 214 tests, no failures.", at: ran + 4 * M },
  ];
  const working = create(RunSchema, {
    id: "demo-builder-2",
    botKey: CLAUDE_BUILDER,
    state: RunState.RUNNING,
    source: RunSource.INFERRED,
    trigger: RunTrigger.USER,
    openedAt: ts(-3 * M),
    lastActivityAt: ts(-2 * M),
    messageCount: 2,
  });
  const asked = [
    { role: MessageRole.USER, text: "Research the new bundler releases and say which one we should try.", at: -3 * M },
    { role: MessageRole.BOT, text: "Reading the release notes of all three first. This one takes a while.", at: -2 * M },
  ];
  const thread = (r: Run, list: { role: MessageRole; text: string; at: number; steps?: MessageInitShape<typeof ToolStepSchema>[] }[]) =>
    list.map((m, i) =>
      create(MessageSchema, { entryId: `${r.id}-e${i + 1}`, runId: r.id, role: m.role, text: m.text, at: ts(m.at), atSource: TimeSource.ENTRY, steps: m.steps ?? [] }),
    );
  const messages = new Map([
    [run.id, thread(run, says)],
    [working.id, thread(working, asked)],
  ]);
  const builder = create(BotSchema, {
    botKey: CLAUDE_BUILDER,
    provider: "claude",
    providerBotId: "demo-builder",
    name: "builder",
    title: "builder",
    description: "Builds the site every night and posts a summary.",
    health: BotHealth.WORKING,
    running: true,
    openRunId: working.id,
    lastActivityAt: ts(-2 * M),
    receiptCompliance: -1,
    routines: [
      create(RoutineSchema, {
        id: "depl_demo_nightly",
        name: "Nightly build",
        schedule: "0 2 * * *",
        timeZone: "UTC",
        state: RoutineState.ACTIVE,
        nextRunAt: timestampFromDate(next),
        actions: [RoutineAction.RUN_NOW, RoutineAction.PAUSE],
        openUrl: "https://platform.claude.com/workspaces/default/deployments",
        prompt: "Run the nightly build and post a summary.",
        runs: [
          { id: "drun_demo_2", at: ts(ran), trigger: RunTrigger.SCHEDULE, state: RoutineRunState.STARTED, runId: run.id },
          { id: "drun_demo_1", at: ts(ran - D), trigger: RunTrigger.SCHEDULE, state: RoutineRunState.FAILED, error: "its environment was archived" },
        ],
      }),
    ],
  });
  const task = create(BotSchema, {
    botKey: DESKTOP_TASK,
    provider: "claude-desktop",
    providerBotId: "demo-daily-review",
    name: "daily-review",
    title: "daily-review",
    description: "Reviews yesterday's commits and lists what needs a follow-up.",
    health: BotHealth.IDLE,
    receiptCompliance: -1,
    routines: [
      create(RoutineSchema, {
        id: "daily-review",
        name: "daily-review",
        scheduleNote: "Set in Claude Desktop",
        state: RoutineState.UNKNOWN,
        cannotStart:
          "Claude Desktop starts local tasks on its own, while the app is open. Semper cannot start them. To run one now, open Claude Desktop, then Code, then Scheduled, and click Run now.",
        openUrl: "https://code.claude.com/docs/en/desktop-scheduled-tasks#manage-scheduled-tasks",
        prompt: "Review yesterday's commits and list what needs a follow-up.",
        runs: [{ id: "demo-desktop-s1", at: ts(-2 * H), state: RoutineRunState.SEEN, inferred: true }],
      }),
    ],
  });
  return {
    bots: [builder, task],
    runs: [run, working],
    messages,
  };
}

/**
 * The demo night as a SemperData source. It starts frozen at `now`; a message
 * you send is queued, accepted, recorded, and answered by a scripted reply,
 * each step announced on WatchEvents like the daemon does.
 */
export function demoData(now: Date = new Date(), opts: DemoOptions = {}): SemperData {
  const demo = build(now, opts.everyAsk ?? false);
  for (const [id, ask] of Object.entries(opts.asks ?? {})) swapAsk(demo, id, ask);
  const startsOn = (provider: string) => !opts.notConnected?.includes(provider);
  demo.bots = demo.bots.filter((b) => startsOn(b.provider));
  demo.interrupts = demo.interrupts.filter((i) => startsOn(i.botKey.split(":")[0] ?? ""));
  const verbs = new Map<string, { status: ReturnType<typeof create<typeof ActionStatusSchema>> }>();
  const replyDelay = opts.replyDelayMs ?? 1_000;
  const acceptDelay = opts.acceptDelayMs ?? 200;
  const deliverDelay = opts.answerDeliverMs ?? 500;
  const confirmDelay = opts.answerConfirmMs ?? 1_500;
  const answers = new Map<string, AnswerAskResponse>();
  const clock = opts.clock ?? (() => new Date());
  const started = clock(); // when this demo "started", for Settings, Usage

  let seq = 1n;
  const log: WatchEventsResponse[] = [];
  const waiters = new Set<() => void>();
  const sends = new Map<string, SendPromptResponse>();
  let sendSeq = 0;
  const files = demoFiles();
  /** True for an agent that reports to Semper: what you send waits until it checks in. */
  const reports = (botKey: string) => isReported(botKey.split(":")[0] ?? "");
  // Keep going (DECISIONS 288): the switch and its words; the demo plays no loop.
  const keepGoing = keepGoingDemo({
    emit: (type, entity) => emit(type, entity),
    clock,
    bots: () => demo.bots,
  });
  /** Every send, as the daemon's sends projection keeps them: for ListBatches. */
  const sentLog: { status: SendStatus; text: string; at: Date; groupId: string }[] = [];
  // Plain Vite starts with one quick group from two hours ago (DECISIONS 146), as the daemon's sends projection keeps it.
  if (opts.everyAsk) {
    const at = new Date(demo.now.getTime() - 9 * S - 2 * H);
    for (const [i, name] of ["research", "triage"].entries()) {
      const status = create(SendStatusSchema, {
        nonce: `demo-quick-n${i + 1}`,
        clientRequestId: `demo-quick-r${i + 1}`,
        botKey: key(name),
        state: SendState.ACCEPTED,
        runId: `demo-${name}-quick`,
        batchId: "demo-quick-1",
      });
      sentLog.push({ status, text: QUICK_TEXT, at, groupId: "" });
    }
  }
  // Like the daemon: the switch is on until turned off, and nothing is known while it is off.
  let versionCheck = true;
  // The demo's links show the glyph: like `semper serve --provider mock`, it asks no site for an icon.
  let siteIcons = true;
  const siteIconsStatus = () => ({ enabled: siteIcons, whyNot: "The demo shows no site icons: it asks no site for anything." });
  const versionStatus = () =>
    create(
      VersionStatusSchema,
      opts.newerRelease
        ? {
            version: "0.1.0",
            releaseBuild: true,
            checkEnabled: versionCheck,
            updateCommand: INSTALL_COMMAND,
            ...(versionCheck
              ? {
                  checkedAt: timestampFromDate(new Date(demo.now.getTime() - 2 * H)),
                  newer: {
                    version: "0.1.1",
                    name: "Semper 0.1.1: a calmer Inbox",
                    url: "https://github.com/dalton-hq/semper/releases/latest",
                    publishedAt: timestampFromDate(new Date(demo.now.getTime() - 26 * H)),
                  },
                }
              : {}),
          }
        : { version: "0.1.0", releaseBuild: true, checkEnabled: versionCheck, whyNot: "The demo does not check for new versions." },
    );
  const logSend = (status: SendStatus) => {
    const i = sentLog.findIndex((x) => x.status.nonce === status.nonce);
    if (i >= 0) sentLog[i] = { ...sentLog[i]!, status };
  };

  const emit = (type: string, entity: WatchEventsResponse["entity"]) => {
    seq += 1n;
    log.push(create(WatchEventsResponseSchema, { seq, type, entity }));
    if (log.length > 500) log.shift();
    for (const w of [...waiters]) w();
  };

  const nameOf = (botKey: string) => botKey.replace(/^[^:]*:(demo-)?/, "");
  const groups = groupsDemo({ bots: () => demo.bots, emit: (type, entity) => emit(type, entity), clock, start: demo.now });
  // Plain Vite starts with one note pinned for everyone, so the composers show it (DECISIONS 110).
  const notes = notesDemo({
    bots: () => demo.bots,
    groups: () => groups.all(),
    emit: (type, entity) => emit(type, entity),
    clock,
    start: opts.everyAsk
      ? [
          create(NoteSchema, {
            id: "note_demo-freeze",
            text: "Freeze deploys until Monday.",
            scope: NoteScope.EVERYONE,
            pinnedAt: timestampFromDate(new Date(demo.now.getTime() - 2 * H)),
            approxTokens: 7,
          }),
        ]
      : [],
  });
  // Plain Vite starts with blog starred, so the sidebar shows Favorites (DECISIONS 114).
  const favorites = favoritesDemo({
    bots: () => demo.bots,
    groups: () => groups.all(),
    emit: (type, entity) => emit(type, entity),
    clock,
    start: { botKeys: opts.favorites ?? (opts.everyAsk ? [key("blog")] : []), at: new Date(demo.now.getTime() - 3 * H) },
  });
  // Suggested tasks (DECISIONS 260): plain Vite starts with scout's two, sent through Semper's tool.
  const suggestions = suggestionsDemo({
    emit: (type, entity) => emit(type, entity),
    clock,
    start: opts.everyAsk
      ? {
          botKey: SCOUT,
          at: new Date(demo.now.getTime() - 3 * M),
          tasks: [
            { title: "Move two agents to the new agent-kit sign-in", why: "agent-kit 2.4.0 drops the old token flow next month." },
            { title: "Add Lobsters to the morning scan", why: "Three of this week's best links were there first." },
          ],
        }
      : undefined,
  });
  // A few days of changes to the made-up tools and agents (DECISIONS 149).
  const updates = updatesDemo({ now: demo.now, everyAsk: opts.everyAsk ?? false, emit: (type, entity) => emit(type, entity) });
  /** Every agent with what a message to it would do now, like the daemon's GetSnapshot.everyone. */
  const everyone = () =>
    demo.bots
      .filter((b) => !b.gone && !b.isGroup)
      .map((b) =>
        create(GroupMemberSchema, {
          botKey: b.botKey,
          state: b.hidden ? MemberState.HIDDEN : MemberState.READY,
          why: b.hidden ? `Hidden in ${providerName(b.provider)}. It still gets messages.` : "",
        }),
      );

  const putRun = (run: Run) => {
    demo.runs = demo.runs.some((r) => r.id === run.id) ? demo.runs.map((r) => (r.id === run.id ? run : r)) : [...demo.runs, run];
    emit("run.updated", { case: "run", value: run });
  };

  const addMessage = (runId: string, msg: Message) => {
    demo.messages.set(runId, [...(demo.messages.get(runId) ?? []), msg]);
    emit("message.recorded", { case: "message", value: msg });
  };

  const refreshBot = (botKey: string, at: Date) => {
    const open = demo.interrupts.filter((i) => i.botKey === botKey && i.state === InterruptState.OPEN);
    const openRun = demo.runs.find((r) => r.botKey === botKey && r.closedAt === undefined);
    const health = open.some((i) => i.kind !== InterruptKind.MISSED_DUTY)
      ? BotHealth.NEEDS_YOU
      : open.length > 0
        ? BotHealth.MISSED
        : openRun?.state === RunState.RUNNING
          ? BotHealth.WORKING
          : BotHealth.IDLE;
    demo.bots = demo.bots.map((b) =>
      b.botKey === botKey
        ? create(BotSchema, { ...b, health, lastActivityAt: timestampFromDate(at), openRunId: openRun && openRun.state !== RunState.SENDING ? openRun.id : "", openInterrupts: open.length })
        : b,
    );
    const bot = demo.bots.find((b) => b.botKey === botKey);
    if (bot) emit("bot.updated", { case: "bot", value: bot });
  };

  const deliver = (botKey: string, text: string, nonce: string, clientRequestId: string, batchId: string, attachments: Attachment[] = [], replyTo = "") => {
    const at = clock();
    const open = demo.runs.find((r) => r.botKey === botKey && r.closedAt === undefined);
    // A send that opens a run gives it the nonce's id; one into an open run joins it (DECISIONS 034).
    const runId = open?.id ?? `demo-semper-${nonce}`;
    const base =
      open ??
      create(RunSchema, {
        id: runId,
        botKey,
        state: RunState.RUNNING,
        source: RunSource.INFERRED,
        trigger: RunTrigger.SEMPER,
        openedAt: timestampFromDate(at),
      });
    const groupId = sentLog.find((x) => x.status.nonce === nonce)?.groupId ?? "";
    // An agent that reports to Semper: the message waits in Semper until it checks in (DECISIONS 175).
    const held = reports(botKey);
    const accepted = create(SendStatusSchema, { nonce, clientRequestId, botKey, state: held ? SendState.HELD : SendState.ACCEPTED, runId, batchId, groupId });
    logSend(accepted);
    emit(held ? "send.held" : "send.accepted", { case: "send", value: accepted });
    notes.settled(nonce, true);
    suggestions.landed(nonce, runId);
    addMessage(
      runId,
      create(MessageSchema, {
        entryId: held ? `${nonce}:sent` : `${runId}-${nonce}`,
        runId,
        role: MessageRole.USER,
        text,
        at: timestampFromDate(at),
        atSource: held ? TimeSource.SEEN : TimeSource.ENTRY,
        attachments,
        held,
        replyToEntryId: replyTo,
      }),
    );
    // A reply answers the question the run was blocked on (DESIGN 5).
    demo.interrupts = demo.interrupts.map((i) => {
      if (i.runId !== runId || i.kind !== InterruptKind.QUESTION || i.state !== InterruptState.OPEN) return i;
      const done = create(InterruptSchema, { ...i, state: InterruptState.RESOLVED, resolution: "replied", resolvedAt: timestampFromDate(at) });
      emit("interrupt.resolved", { case: "interrupt", value: done });
      return done;
    });
    const asks = demo.interrupts.some((i) => i.runId === runId && i.state === InterruptState.OPEN);
    putRun(
      create(RunSchema, {
        ...base,
        // Words that wait start nothing (DECISIONS 328).
        state: asks ? RunState.WAITING_HUMAN : held && open?.state !== RunState.RUNNING ? RunState.SENDING : RunState.RUNNING,
        lastActivityAt: timestampFromDate(at),
        messageCount: (demo.messages.get(runId) ?? []).length,
      }),
    );
    refreshBot(botKey, at);
    // It answers only once it checks in: the demo's agents that report do not, here.
    if (held) return;

    setTimeout(() => {
      const scripted = REPLIES[nameOf(botKey)] ?? { text: "Got it. I will report back here.", summary: "Answered your message" };
      const reply =
        attachments.length === 0
          ? scripted
          : { ...scripted, text: `I have the ${attachments.length === 1 ? "file" : `${attachments.length} files`} you sent. ${scripted.text}` };
      const when = clock();
      // Suggest tasks: each agent answers with its scripted tasks, as lines Semper reads (DECISIONS 260).
      const tasks: readonly DemoTask[] | undefined = suggestions.isAsk(nonce) ? (SUGGEST_REPLIES[nameOf(botKey)] ?? []) : undefined;
      addMessage(
        runId,
        create(MessageSchema, {
          entryId: `${runId}-${nonce}-reply`,
          runId,
          role: MessageRole.BOT,
          text: tasks ? suggestReplyText(tasks) : reply.text,
          at: timestampFromDate(when),
          atSource: TimeSource.ENTRY,
        }),
      );
      if (tasks) suggestions.answered(nonce, tasks, `${runId}-${nonce}-reply`, runId);
      const current = demo.runs.find((r) => r.id === runId);
      if (!current) return;
      const stillAsks = demo.interrupts.some((i) => i.runId === runId && i.state === InterruptState.OPEN);
      const count = (demo.messages.get(runId) ?? []).length;
      putRun(
        stillAsks
          ? create(RunSchema, { ...current, lastActivityAt: timestampFromDate(when), messageCount: count })
          : create(RunSchema, {
              ...current,
              state: RunState.SUCCEEDED,
              source: RunSource.RECEIPT,
              summary: reply.summary,
              lastActivityAt: timestampFromDate(when),
              closedAt: timestampFromDate(when),
              receipt: create(ReceiptSchema, { v: 1, status: ReceiptStatus.OK, summary: reply.summary, dutyId: current.dutyId, artifacts: current.artifacts }),
              messageCount: count,
            }),
      );
      refreshBot(botKey, when);
    }, replyDelay);
  };

  // The made-up platforms are always fine. A retry reads one again at once.
  const ok = (provider: string, credentialSource: string, address: string, verbs: Verb[] = []): ProviderStatus => {
    const at = timestampFromDate(new Date(demo.now.getTime() - 4 * S));
    return create(ProviderStatusSchema, { provider, health: ProviderHealth.OK, lastPollAt: at, lastOkAt: at, credentialSource, address, verbs });
  };
  // Connect and Disconnect act on these by name only: no agents appear or go.
  let hermes: ProviderStatus | undefined = startsOn("hermes") ? ok("hermes", "keychain", "http://127.0.0.1:8642", [Verb.STOP]) : undefined;
  const keyed = new Map<string, ProviderStatus>();
  if (startsOn("claude")) keyed.set("claude", ok("claude", "keychain", "https://api.anthropic.com", [Verb.STOP]));
  if (opts.everyAsk) keyed.set("claude-desktop", ok("claude-desktop", "local-files", "~/.claude"));
  // Each says what its agents take with a message (DECISIONS 133).
  // Official mode: on in plain Vite, with scout; off in tests until the setup turns it on (DECISIONS 175).
  // Hooks (DECISIONS 218): a made-up mailbox and one hook on blog. A hook sends like the daemon's: not to a group or a gone agent.
  const hooks = hooksDemo({
    now: demo.now,
    sendProblem: (botKey) => {
      const b = demo.bots.find((x) => x.botKey === botKey);
      if (!b) return "That agent is not in Semper.";
      if (b.isGroup) return "This is a group chat: pick one of its agents.";
      if (b.gone) return "This agent is gone.";
      return undefined;
    },
  });
  // Semper's own bots (DECISIONS 339): none at first. One made here joins the agents.
  const semperBots = semperBotsDemo({ now: () => demo.now, roster: demo.bots });
  const official = officialDemo({ agents: () => demo.bots.filter((b) => isOfficialKey(b.botKey)).map((b) => b.providerBotId), now: demo.now, on: opts.everyAsk ?? false });
  // The connector's platforms: on where the night has an agent, as if you allowed it days ago (DECISIONS 304).
  const connector = connectorDemo({
    agents: (p) => demo.bots.filter((b) => b.provider === p).map((b) => b.providerBotId),
    startsOn,
    now: () => demo.now,
    addressChange: opts.addressChange ?? false,
  });
  const providers = () =>
    [...(hermes ? [hermes] : []), ...keyed.values(), ...connector.providers(), ...(official.provider() ? [official.provider()!] : [])].map((p) =>
      create(ProviderStatusSchema, {
        ...p,
        ...updates.withVersion(p),
        attachments: DEMO_LIMITS[p.provider] ?? create(AttachmentLimitsSchema, { whyNot: `${providerName(p.provider)} takes text only.` }),
        replies: false,
      }),
    );

  const rejected = (error: string) => create(SendPromptResponseSchema, { state: SendState.REJECTED, error });

  const putInterrupt = (next: Interrupt, type: string) => {
    demo.interrupts = demo.interrupts.map((i) => (i.id === next.id ? next : i));
    emit(type, { case: "interrupt", value: next });
  };

  /** The item Not now or Dismiss acts on, or the daemon's refusal. */
  const setAsideTarget = (id: string, markMet: boolean): Interrupt => {
    const it = demo.interrupts.find((i) => i.id === id);
    if (!it) throw new ConnectError("Nothing waits with that id", Code.NotFound);
    if (markMet && it.kind !== InterruptKind.MISSED_DUTY) throw new ConnectError("Only a missed deadline can be marked as done", Code.InvalidArgument);
    if (it.kind === InterruptKind.PROVIDER_DOWN) throw new ConnectError(`This clears by itself when ${providerName(it.botKey.split(":")[0] ?? "")} answers again`, Code.FailedPrecondition);
    if (it.state === InterruptState.RESOLVING) throw new ConnectError("An answer to this is already on its way", Code.FailedPrecondition);
    if (it.state !== InterruptState.OPEN && it.state !== InterruptState.SNOOZED) throw new ConnectError("This no longer waits for you", Code.FailedPrecondition);
    return it;
  };

  /** What the made-up agent says once its ask is answered, and the report that closes the run. */
  const afterAnswer = (botKey: string, label: string, skipped: boolean, action?: AskAction): { text: string; summary: string } => {
    switch (action) {
      case AskAction.APPROVE:
        if (nameOf(botKey) === "research") return { text: "Thanks. The brief is posted in #reliability.", summary: "Posted the brief in #reliability" };
        if (nameOf(botKey) === "inbox") return { text: "Sent the reply to Dana.", summary: "Sent the reply about the outage" };
        return { text: "Cleared the build cache. Disk is at 61% now.", summary: "Freed disk space on the build runner" };
      case AskAction.DENY:
        if (nameOf(botKey) === "research") return { text: "Okay. I will share the brief another way.", summary: "Kept the brief out of Slack" };
        if (nameOf(botKey) === "inbox") return { text: "Okay. I will not reply for now.", summary: "Left the customer's question for later" };
        return { text: "Okay, I left the cache alone.", summary: "Left the build cache alone" };
      case AskAction.CHANGE:
        return { text: "Got it. I set that version aside and will bring you a new one with your changes.", summary: "Working on a new version" };
    }
    if (nameOf(botKey) === "social") {
      if (skipped || label === "Not now") return { text: "Okay. The post stays a draft for now.", summary: "Kept the post as a draft" };
      return { text: "Published. The weekly changelog post is live on the company page.", summary: "Published the weekly changelog post" };
    }
    return skipped
      ? { text: "Skipped. I will leave it for now.", summary: "Left the question for later" }
      : label
        ? { text: `Got it: ${label}. Carrying on.`, summary: `Went with ${label}` }
        : { text: "Got it. Carrying on.", summary: "Carried on" };
  };

  // Like the daemon: queued (action.requested), then the agent takes it (action.delivered),
  // then a read shows it answered: the interrupt resolves, with no action event of its own.
  const settleAnswer = (
    interruptId: string,
    status: (state: ActionState, error?: string) => ReturnType<typeof create<typeof ActionStatusSchema>>,
    label: string,
    skip: boolean,
    action?: AskAction,
  ) => {
    setTimeout(() => {
      const it = demo.interrupts.find((i) => i.id === interruptId);
      if (!it) return;
      const delivered = status(ActionState.DELIVERED);
      putInterrupt(create(InterruptSchema, { ...it, pending: delivered }), "interrupt.updated");
      emit("action.delivered", { case: "action", value: delivered });

      setTimeout(() => {
        const cur = demo.interrupts.find((i) => i.id === interruptId);
        if (!cur?.ask) return;
        const at = clock();
        const chose = action === AskAction.CHOOSE;
        const ask = create(AskSchema, {
          ...cur.ask,
          answeredValue: chose ? label : "",
          skipped: skip && cur.ask.kind === "choice",
          status: skip ? "skipped" : "answered",
          actions: [],
        });
        putInterrupt(
          create(InterruptSchema, {
            ...cur,
            ask,
            pending: undefined,
            state: InterruptState.RESOLVED,
            resolution: skip ? "skipped" : "answered",
            resolvedAt: timestampFromDate(at),
          }),
          "interrupt.resolved",
        );
        // The message that asked shows the answer too.
        const runMsgs = demo.messages.get(cur.runId) ?? [];
        demo.messages.set(
          cur.runId,
          runMsgs.map((m) => {
            if (m.entryId !== ask.entryId) return m;
            const updated = create(MessageSchema, { ...m, ask });
            emit("message.updated", { case: "message", value: updated });
            return updated;
          }),
        );
        refreshBot(cur.botKey, at);

        // The agent carries on, and reports back a moment later.
        const run = demo.runs.find((r) => r.id === cur.runId);
        const stillAsks = demo.interrupts.some((i) => i.runId === cur.runId && i.state === InterruptState.OPEN);
        if (!run || stillAsks) return;
        putRun(create(RunSchema, { ...run, state: RunState.RUNNING, lastActivityAt: timestampFromDate(at) }));
        setTimeout(() => {
          const now2 = clock();
          const done = afterAnswer(cur.botKey, label, skip, action);
          addMessage(
            run.id,
            create(MessageSchema, {
              entryId: `${run.id}-${interruptId}-after`,
              runId: run.id,
              role: MessageRole.BOT,
              text: done.text,
              at: timestampFromDate(now2),
              atSource: TimeSource.ENTRY,
            }),
          );
          const latest = demo.runs.find((r) => r.id === run.id) ?? run;
          putRun(
            create(RunSchema, {
              ...latest,
              state: RunState.SUCCEEDED,
              source: RunSource.RECEIPT,
              summary: done.summary,
              lastActivityAt: timestampFromDate(now2),
              closedAt: timestampFromDate(now2),
              receipt: create(ReceiptSchema, { v: 1, status: ReceiptStatus.OK, summary: done.summary, dutyId: latest.dutyId, artifacts: latest.artifacts }),
              messageCount: (demo.messages.get(run.id) ?? []).length,
            }),
          );
          refreshBot(cur.botKey, now2);
        }, replyDelay);
      }, confirmDelay);
    }, deliverDelay);
  };

  /**
   * An answer to an agent that reports to Semper, like the daemon's: Semper
   * keeps it until the agent checks in, so the ask closes at once, and the
   * answer shows in the asking run, held (DECISIONS 175).
   */
  const answerHeld = (it: Interrupt, action: AskAction, values: readonly string[], text: string, clientRequestId: string): AnswerAskResponse => {
    const ask = it.ask!;
    let words = "";
    if (action === AskAction.CHOOSE) {
      const option = values.length === 1 ? ask.options.find((o) => o.value === values[0]) : undefined;
      if (!option) throw new ConnectError("Pick one of the options", Code.InvalidArgument);
      words = option.label;
    } else if (action === AskAction.CUSTOM) {
      words = text.trim();
      if (!words) throw new ConnectError("Type an answer", Code.InvalidArgument);
    } else {
      throw new ConnectError("an agent that reports to Semper takes answers in words", Code.FailedPrecondition);
    }
    const status = (state: ActionState, note = "") =>
      create(ActionStatusSchema, { clientRequestId, interruptId: it.id, botKey: it.botKey, action, state, note });
    const queued = status(ActionState.QUEUED);
    const pending = create(InterruptSchema, { ...it, state: InterruptState.RESOLVING, pending: queued, error: "" });
    putInterrupt(pending, "interrupt.updated");
    emit("action.requested", { case: "action", value: queued });
    const res = create(AnswerAskResponseSchema, { interrupt: pending, status: queued });
    if (clientRequestId) answers.set(clientRequestId, res);
    setTimeout(() => {
      const at = clock();
      emit("action.delivered", { case: "action", value: status(ActionState.DELIVERED, NOTE_HELD) });
      sendSeq += 1;
      addMessage(
        it.runId,
        create(MessageSchema, {
          entryId: `n${sendSeq}:answer`,
          runId: it.runId,
          role: MessageRole.USER,
          text: words,
          at: timestampFromDate(at),
          atSource: TimeSource.SEEN,
          replyToEntryId: ask.entryId,
          held: true,
        }),
      );
      const answered = create(AskSchema, { ...ask, answeredValue: action === AskAction.CHOOSE ? words : "", status: "answered", actions: [] });
      putInterrupt(
        create(InterruptSchema, { ...it, ask: answered, pending: undefined, state: InterruptState.RESOLVED, resolution: "answered", resolvedAt: timestampFromDate(at) }),
        "interrupt.resolved",
      );
      const run = demo.runs.find((x) => x.id === it.runId);
      if (run) putRun(create(RunSchema, { ...run, state: isOfficialKey(it.botKey) ? RunState.SENDING : RunState.RUNNING, lastActivityAt: timestampFromDate(at), messageCount: (demo.messages.get(run.id) ?? []).length }));
      refreshBot(it.botKey, at);
    }, deliverDelay);
    return res;
  };

  /** The rules' answer (DECISIONS 092), as the daemon's AskSemper gives it. */
  const rulesAnswer = (text: string, lastVisit: Timestamp | undefined) => {
    if ([...text].length > 2000) throw new ConnectError("Ask in at most 2,000 characters.", Code.InvalidArgument);
    return demoAsk(text, lastVisit ? timestampDate(lastVisit) : undefined, {
      now: demo.now,
      bots: demo.bots,
      runs: demo.runs,
      interrupts: demo.interrupts,
      duties: demo.duties,
      groups: groups.all(),
      providers: providers().map((p) => ({ name: providerName(p.provider), lastRead: p.lastPollAt ? timestampDate(p.lastPollAt) : demo.now })),
    });
  };

  const api: Omit<SemperData, ControlCalls> = {
    async getSnapshot(req) {
      const r = create(GetSnapshotRequestSchema, req);
      const max = demo.now.getTime() - 7 * D;
      const since = r.since ? Math.max(timestampDate(r.since).getTime(), max) : demo.now.getTime() - 12 * H;
      const closed = demo.runs.filter((x) => x.closedAt !== undefined && timestampDate(x.closedAt).getTime() >= since);
      const shown = new Set([InterruptState.OPEN, InterruptState.SNOOZED, InterruptState.RESOLVING]);
      return create(GetSnapshotResponseSchema, {
        seq,
        bots: demo.bots,
        interrupts: demo.interrupts.filter((i) => shown.has(i.state)),
        recentRuns: closed.sort(newestFirst).slice(0, 2000),
        openRuns: demo.runs.filter((x) => x.closedAt === undefined).sort(newestFirst),
        duties: demo.duties,
        providers: providers(),
        groups: groups.all(),
        notes: notes.active(),
        everyone: everyone(),
        favorites: favorites.all(),
        unseenUpdates: updates.unseen(),
        suggestions: suggestions.all(),
        suggestAsks: suggestions.asks(),
        keepGoing: keepGoing.all(),
        chats: demoChats(demo.runs),
        serverTime: timestampFromDate(demo.now),
      });
    },
    async listRuns(req) {
      const r = create(ListRunsRequestSchema, req);
      const limit = Math.min(100, r.limit > 0 ? r.limit : 30);
      const mine = demo.runs.filter((x) => x.botKey === r.botKey && (r.chatId === undefined || x.chatId === r.chatId)).sort(newestFirst);
      const from = r.beforeRunId ? mine.findIndex((x) => x.id === r.beforeRunId) + 1 : 0;
      const page = mine.slice(from, from + limit);
      const more = from + limit < mine.length;
      return create(ListRunsResponseSchema, { runs: page, nextBeforeRunId: more ? (page.at(-1)?.id ?? "") : "" });
    },
    async listChats(req) {
      const botKey = req.botKey ?? "";
      if (req.query) {
        const nameOf = (c: Chat) => demo.bots.find((b) => b.botKey === c.botKey)?.name ?? "";
        const found = demoChats(demo.runs).filter((c) => holdsWords(req.query ?? "", c.title, nameOf(c)));
        return create(ListChatsResponseSchema, { chats: found.slice(0, req.limit || 50) });
      }
      return create(ListChatsResponseSchema, {
        chats: demoChats(demo.runs).filter((c) => c.botKey === botKey),
        other: demo.runs.some((x) => x.botKey === botKey && x.chatId === ""),
      });
    },
    async getRun(req): Promise<GetRunResponse> {
      const run = demo.runs.find((x) => x.id === req.runId);
      if (!run) throw new ConnectError(`run ${req.runId ?? ""} not found`, Code.NotFound);
      return create(GetRunResponseSchema, { run, messages: demo.messages.get(run.id) ?? [] });
    },
    async sendPrompt(req) {
      const r = create(SendPromptRequestSchema, req);
      const first = r.clientRequestId ? sends.get(r.clientRequestId) : undefined;
      if (first) return first;
      let res: SendPromptResponse;
      if (!demo.bots.some((b) => b.botKey === r.botKey)) res = rejected("Semper does not know this agent");
      else if (r.text.trim() === "" && r.attachments.length === 0) res = rejected("The message is empty");
      else if (r.text.length > 1_000_000) res = rejected("The message is longer than 1,000,000 characters");
      else {
        const inBatch = r.batchId ? sentLog.filter((x) => x.status.batchId === r.batchId).length : 0;
        if (inBatch >= 10) throw new ConnectError("Semper sends to at most 10 agents at once.", Code.FailedPrecondition);
        groups.checkSend(r.groupId, r.botKey);
        notes.checkSend(r.noteIds, r.botKey, r.text);
        suggestions.checkSend(r);
        const sentFiles = files.check(r.botKey.split(":")[0] ?? "", r.attachments);
        sendSeq += 1;
        const nonce = `n${sendSeq}`;
        res = create(SendPromptResponseSchema, { nonce, state: SendState.QUEUED });
        const queued = create(SendStatusSchema, {
          nonce,
          clientRequestId: r.clientRequestId,
          botKey: r.botKey,
          state: SendState.QUEUED,
          batchId: r.batchId,
          groupId: r.groupId,
        });
        sentLog.push({ status: queued, text: r.text, at: clock(), groupId: r.groupId });
        groups.used(r.groupId);
        notes.queued(r.noteIds, r.botKey, nonce);
        suggestions.sent(r, nonce);
        setTimeout(() => deliver(r.botKey, r.text, nonce, r.clientRequestId, r.batchId, sentFiles, r.replyToEntryId), acceptDelay);
      }
      if (r.clientRequestId) sends.set(r.clientRequestId, res);
      return res;
    },
    ...groups.methods,
    ...notes.methods,
    ...files.methods,
    ...favorites.methods,
    ...suggestions.methods,
    ...keepGoing.methods,
    ...updates.methods,
    ...official.methods,
    ...connector.methods,
    ...hooks.methods,
    ...semperBots.methods,
    getOwnBotSetup: async () => create(GetOwnBotSetupResponseSchema, {
      command: "/Users/you/.semper/bin/semper",
      userHome: "/Users/you",
      // The daemon's prompt (internal/localbot/prompt.md), shortened.
      prompt:
        "Connect the bot in this project to Semper, so that I see there what it does and answer its questions.\n\n" +
        "Semper is an app on this computer. A bot reaches it with one command. There is no key, no sign-in and nothing to install:\n\n" +
        "/Users/you/.semper/bin/semper bot --help\n\n" +
        'What it did:\n  /Users/you/.semper/bin/semper bot report NAME "Refunded order 12"\nWhat I must decide:\n  /Users/you/.semper/bin/semper bot ask NAME "Refund order 12?" --option Yes --option No',
    }),
    async suggestTargets(req) {
      const r = create(SuggestTargetsRequestSchema, req);
      if ([...r.text].length > 2000) throw new ConnectError("Write at most 2,000 characters.", Code.InvalidArgument);
      const reach = new Set(everyone().map((m) => m.botKey));
      const out = demoSuggest(r.text, {
        bots: demo.bots.filter((b) => reach.has(b.botKey)),
        duties: demo.duties,
        runs: demo.runs,
        groups: groups.all(),
        now: demo.now,
      });
      return create(SuggestTargetsResponseSchema, { suggestions: out.suggestions, by: "rules", note: out.note });
    },
    async askSemper(req) {
      const r = create(AskSemperRequestSchema, req);
      return create(AskSemperResponseSchema, { answer: rulesAnswer(r.text, r.lastVisit) });
    },
    // The demo has no model and no key (DECISIONS 159): its Ask Semper answers by
    // rules, and says that a model answers here once set up in your own Semper.
    async getAskModel() {
      return create(GetAskModelResponseSchema, { model: { available: false, whyNot: DEMO_NO_MODEL, sends: RULES_SEND_NOTHING } });
    },
    async findLocalModels() {
      return create(FindLocalModelsResponseSchema, {});
    },
    async findInstalledAgents() {
      return create(FindInstalledAgentsResponseSchema, {});
    },
    async setAskModel() {
      throw new ConnectError(DEMO_NO_MODEL, Code.FailedPrecondition);
    },
    async *askSemperStream(req) {
      const r = create(AskSemperStreamRequestSchema, req);
      yield create(AskSemperStreamResponseSchema, { event: { case: "answer", value: { local: rulesAnswer(r.text, r.lastVisit) } } });
    },
    async searchThread(req) {
      return demoSearchThread(create(SearchThreadRequestSchema, req), { runs: demo.runs, messages: demo.messages });
    },
    async getAgentTokens(req) {
      return demoAgentTokens(create(GetAgentTokensRequestSchema, req), demo.runs, demo.now);
    },
    async listOutputs(req) {
      const r = create(ListOutputsRequestSchema, req);
      if ([...r.query].length > 200) throw new ConnectError("Search with at most 200 characters.", Code.InvalidArgument);
      return demoOutputs(r, { runs: demo.runs, messages: demo.messages });
    },
    async listBatches(req) {
      const r = create(ListBatchesRequestSchema, req);
      const limit = r.limit > 0 ? Math.min(100, r.limit) : 20;
      const ids: string[] = [];
      for (const x of [...sentLog].reverse()) {
        const id = x.status.batchId;
        if (id && !ids.includes(id) && (!r.groupId || x.groupId === r.groupId) && (!r.batchId || id === r.batchId)) ids.push(id);
      }
      const batches = ids.slice(0, limit).map((id) => {
        const rows = sentLog.filter((x) => x.status.batchId === id);
        const first = rows[0]!;
        return create(BatchSchema, { id, groupId: first.groupId, text: first.text, at: timestampFromDate(first.at), sends: rows.map((x) => x.status) });
      });
      return create(ListBatchesResponseSchema, { batches });
    },
    async *watchEvents(req, options) {
      const r = create(WatchEventsRequestSchema, req);
      const signal = options?.signal;
      let after = r.afterSeq;
      // Like the daemon: a heartbeat at once, then the backlog, then live events.
      yield create(WatchEventsResponseSchema, { heartbeat: true });
      while (!signal?.aborted) {
        for (const ev of log) {
          if (ev.seq <= after) continue;
          after = ev.seq;
          yield ev;
        }
        await new Promise<void>((resolve) => {
          const done = () => {
            waiters.delete(done);
            resolve();
          };
          waiters.add(done);
          signal?.addEventListener("abort", done, { once: true });
        });
      }
    },
    async setViewing() {
      return create(SetViewingResponseSchema, {});
    },
    async getProviderStatus() {
      return create(GetProviderStatusResponseSchema, { providers: providers() });
    },
    async getVersionStatus() {
      return create(GetVersionStatusResponseSchema, { status: versionStatus() });
    },
    async getUsage() {
      return demoUsage(started, clock(), providers(), versionStatus(), connector.relay());
    },
    // The demo is never the lab (DECISIONS 235).
    async getServerInfo() {
      return create(GetServerInfoResponseSchema, { version: "dev" });
    },
    // The demo pairs no phone: a phone pairs with a real Semper (DECISIONS 222).
    async listDevices() {
      return create(ListDevicesResponseSchema, {});
    },
    async revokeDevice() {
      throw new ConnectError(DEMO_NO_DEVICES, Code.FailedPrecondition);
    },
    async startPairing() {
      throw new ConnectError(DEMO_NO_DEVICES, Code.FailedPrecondition);
    },
    // eslint-disable-next-line require-yield
    async *watchPairing() {
      throw new ConnectError(DEMO_NO_DEVICES, Code.FailedPrecondition);
    },
    async confirmPairing() {
      throw new ConnectError(DEMO_NO_DEVICES, Code.FailedPrecondition);
    },
    async cancelPairing() {
      throw new ConnectError(DEMO_NO_DEVICES, Code.FailedPrecondition);
    },
    async getSiteIcons() {
      return create(GetSiteIconsResponseSchema, { siteIcons: siteIconsStatus() });
    },
    async setSiteIcons(req) {
      siteIcons = req.enabled ?? false;
      return create(SetSiteIconsResponseSchema, { siteIcons: siteIconsStatus() });
    },
    // The made-up GitHub says the same thing again.
    async checkVersion() {
      return create(CheckVersionResponseSchema, { status: versionStatus() });
    },
    async setVersionCheck(req) {
      versionCheck = req.enabled ?? false;
      return create(SetVersionCheckResponseSchema, { status: versionStatus() });
    },
    async connectProvider(req) {
      const at = timestampFromDate(clock());
      if (req.provider === "claude" || req.provider === "claude-routines") {
        if (!req.apiKey) throw new ConnectError("paste the key or token", Code.InvalidArgument);
        if (req.provider === "claude-routines" && !/^https:\/\/api\.anthropic\.com\/v1\/claude_code\/routines\/trig_[A-Za-z0-9]+\/fire$/.test((req.baseUrl ?? "").trim())) {
          throw new ConnectError("paste the routine's fire URL from claude.ai/code/routines", Code.InvalidArgument);
        }
        // Like the daemon: a workspace id, or a Console address inside the workspace (DECISIONS 103).
        const ws = req.provider === "claude" ? (req.workspaceId ?? "").trim() : "";
        const found = /^(?:https:\/\/platform\.claude\.com\/workspaces\/)?(wrkspc_[A-Za-z0-9]{1,64}|default)(?:[/?#].*)?$/i.exec(ws);
        if (ws && !found) {
          throw new ConnectError("a workspace id starts with wrkspc_, such as wrkspc_01abc. Leave it empty for the Default workspace", Code.InvalidArgument);
        }
        const status = create(ProviderStatusSchema, {
          provider: req.provider,
          health: ProviderHealth.OK,
          lastPollAt: at,
          lastOkAt: at,
          credentialSource: "keychain",
          address: "https://api.anthropic.com",
          verbs: req.provider === "claude" ? [Verb.STOP] : [],
          workspaceId: found && found[1]!.toLowerCase() !== "default" ? found[1] : "",
        });
        keyed.set(req.provider, status);
        emit("provider.updated", { case: "provider", value: status });
        return create(ConnectProviderResponseSchema, { status });
      }
      if (req.provider !== "hermes") throw new ConnectError(`"${req.provider ?? ""}" cannot be connected this way: use hermes, claude or claude-routines`, Code.InvalidArgument);
      // The daemon's address policy, in short (DECISIONS 109): this computer over http
      // or https, another machine over https only, never user info or a query.
      const base = (req.baseUrl ?? "").trim() || "http://127.0.0.1:8642";
      const local = /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(:\d+)?(\/[^?#@]*)?$/i.test(base);
      if (!local && /^http:\/\/[^/?#@]+(\/[^?#@]*)?$/i.test(base)) {
        throw new ConnectError(
          "Use an https address for a Hermes on another machine. Tailscale Serve or a reverse proxy gives you one.",
          Code.InvalidArgument,
        );
      }
      if (!local && !/^https:\/\/[a-z0-9.-]+(:\d+)?(\/[^?#@]*)?$/i.test(base)) {
        throw new ConnectError(
          "Semper cannot use that Hermes address. Use http://127.0.0.1:8642 on this computer, or an https address for another machine.",
          Code.InvalidArgument,
        );
      }
      if (!req.apiKey) throw new ConnectError("paste the API key: API_SERVER_KEY in ~/.hermes/.env", Code.InvalidArgument);
      hermes = create(ProviderStatusSchema, {
        provider: "hermes",
        health: ProviderHealth.OK,
        lastPollAt: at,
        lastOkAt: at,
        credentialSource: "keychain",
        address: base.replace(/\/+$/, "").replace(/^https:\/\/([^/]+):443(?=\/|$)/i, "https://$1"),
      });
      emit("provider.updated", { case: "provider", value: hermes });
      return create(ConnectProviderResponseSchema, { status: hermes });
    },
    async actOnRoutine(req) {
      const botKey = req.botKey ?? "";
      const bot = demo.bots.find((b) => b.botKey === botKey);
      const r = bot?.routines.find((x) => x.id === req.routineId);
      if (!bot || !r) throw new ConnectError(`no routine ${req.routineId ?? ""}`, Code.NotFound);
      const first = req.clientRequestId ? verbs.get(req.clientRequestId) : undefined;
      if (first) return create(ActOnRoutineResponseSchema, { status: first.status });
      const action = req.action ?? RoutineAction.UNSPECIFIED;
      if (!r.actions.includes(action)) throw new ConnectError(r.cannotStart || "Semper cannot do that for this routine.", Code.FailedPrecondition);
      const status = (state: ActionState) =>
        create(ActionStatusSchema, { clientRequestId: req.clientRequestId ?? "", botKey, verb: Verb.ROUTINE, routineId: r.id, routineAction: action, state });
      const queued = status(ActionState.QUEUED);
      if (req.clientRequestId) verbs.set(req.clientRequestId, { status: queued });
      emit("action.requested", { case: "action", value: queued });
      setTimeout(() => {
        emit("action.delivered", { case: "action", value: status(ActionState.DELIVERED) });
        // The roster read after it shows the new state, as the daemon's does.
        demo.bots = demo.bots.map((b) =>
          b.botKey === botKey ? create(BotSchema, { ...b, routines: b.routines.map((x) => (x.id === r.id ? afterRoutineAction(x, action) : x)) }) : b,
        );
        const next = demo.bots.find((b) => b.botKey === botKey);
        if (next) emit("bot.updated", { case: "bot", value: next });
      }, deliverDelay);
      return create(ActOnRoutineResponseSchema, { status: queued });
    },
    async disconnectProvider(req) {
      if (req.provider === "claude" || req.provider === "claude-routines") {
        if (!req.botId) keyed.delete(req.provider);
        return create(DisconnectProviderResponseSchema, {});
      }
      if (req.provider !== "hermes") throw new ConnectError(`"${req.provider ?? ""}" cannot be disconnected this way`, Code.InvalidArgument);
      hermes = undefined;
      return create(DisconnectProviderResponseSchema, {});
    },
    async answerAsk(req) {
      const r = create(AnswerAskRequestSchema, req);
      // The same request id twice is one answer, like the daemon.
      const first = r.clientRequestId ? answers.get(r.clientRequestId) : undefined;
      if (first) return first;
      const it = demo.interrupts.find((i) => i.id === r.interruptId);
      if (it?.state === InterruptState.RESOLVING) throw new ConnectError("An answer is already on its way", Code.FailedPrecondition);
      if (!it || (it.state !== InterruptState.OPEN && it.state !== InterruptState.SNOOZED)) throw new ConnectError("This ask is no longer open", Code.FailedPrecondition);
      const ask = it.ask;
      if (!ask) throw new ConnectError("Semper cannot answer this ask", Code.FailedPrecondition);
      if (r.entryHash && r.entryHash !== ask.entryHash) throw new ConnectError("The ask changed since you saw it", Code.FailedPrecondition);
      if (!ask.actions.includes(r.action)) throw new ConnectError(ask.whyNot || "Semper cannot do that here", Code.FailedPrecondition);
      if (reports(it.botKey)) return answerHeld(it, r.action, r.values, r.text, r.clientRequestId);
      let label = "";
      if (r.action === AskAction.CHOOSE) {
        const option = r.values.length === 1 ? ask.options.find((o) => o.value === r.values[0]) : undefined;
        if (!option) throw new ConnectError("Pick one of the options", Code.InvalidArgument);
        label = option.label;
      } else if (r.action === AskAction.SEND_DRAFT && !r.entryHash) {
        throw new ConnectError("send the draft's entry_hash: Semper sends only the version you saw", Code.InvalidArgument);
      } else if (r.action === AskAction.CHANGE && (r.text.trim() === "" || r.values.length > 0)) {
        throw new ConnectError("say what to change, in 1 to 4000 characters", Code.InvalidArgument);
      } else if ((r.action === AskAction.SIGN_IN || r.action === AskAction.GIVE_SECRET) && r.formValues.length === 0) {
        // What was typed goes nowhere here: the demo only checks something came.
        throw new ConnectError("type something to send", Code.InvalidArgument);
      } else if (![AskAction.SKIP, AskAction.APPROVE, AskAction.DENY, AskAction.SEND_DRAFT, AskAction.DISCARD, AskAction.SIGN_IN, AskAction.GIVE_SECRET, AskAction.CHANGE].includes(r.action)) {
        throw new ConnectError("Semper cannot do that here", Code.Unimplemented);
      }
      // An email you edited: checked like the daemon checks it.
      if (r.draft) {
        if (r.action !== AskAction.SEND_DRAFT) throw new ConnectError("an edited draft goes only with SEND_DRAFT", Code.InvalidArgument);
        const problem = sendProblem(r.draft);
        if (problem) throw new ConnectError(problem, Code.InvalidArgument);
      }
      const status = (state: ActionState, error = "") =>
        create(ActionStatusSchema, { clientRequestId: r.clientRequestId, interruptId: it.id, botKey: it.botKey, action: r.action, state, error });
      // Like the daemon: the ask is resolving while the answer goes out.
      const queued = status(ActionState.QUEUED);
      const pending = create(InterruptSchema, { ...it, state: InterruptState.RESOLVING, pending: queued, error: "" });
      putInterrupt(pending, "interrupt.updated");
      emit("action.requested", { case: "action", value: queued });
      const res = create(AnswerAskResponseSchema, { interrupt: pending, status: queued });
      if (r.clientRequestId) answers.set(r.clientRequestId, res);
      settleAnswer(it.id, status, label, r.action === AskAction.SKIP, r.action);
      return res;
    },
    // The verbs (DECISIONS 077, 078), like the daemon: queued, then the platform takes it.
    async stopRun(req) {
      const botKey = req.botKey ?? "";
      const bot = demo.bots.find((b) => b.botKey === botKey);
      if (!bot) throw new ConnectError(`no agent ${botKey}`, Code.NotFound);
      const first = req.clientRequestId ? verbs.get(req.clientRequestId) : undefined;
      if (first) return create(StopRunResponseSchema, { status: first.status });
      keepGoing.stopped(botKey); // the person's Stop turns Keep going off
      const status = (state: ActionState, note = "") =>
        create(ActionStatusSchema, { clientRequestId: req.clientRequestId ?? "", botKey, verb: Verb.STOP, runId: req.runId ?? "", state, note });
      const queued = status(ActionState.QUEUED);
      if (req.clientRequestId) verbs.set(req.clientRequestId, { status: queued });
      emit("action.requested", { case: "action", value: queued });
      setTimeout(() => {
        const at = clock();
        // A run that waits on a question is still a run in progress: Stop ends it too (DECISIONS 270).
        const run = demo.runs.find((r) => r.botKey === botKey && r.closedAt === undefined);
        const was = (demo.bots.find((b) => b.botKey === botKey)?.running ?? false) || run !== undefined;
        emit("action.delivered", { case: "action", value: status(ActionState.DELIVERED, was ? "" : "Nothing was running.") });
        if (!was) return;
        demo.bots = demo.bots.map((b) => (b.botKey === botKey ? create(BotSchema, { ...b, running: false }) : b));
        if (run) {
          addMessage(
            run.id,
            create(MessageSchema, { entryId: `${run.id}-stopped`, runId: run.id, role: MessageRole.SYSTEM, text: "The run was stopped.", at: timestampFromDate(at), atSource: TimeSource.ENTRY }),
          );
          putRun(create(RunSchema, { ...run, state: RunState.SETTLED, closedAt: timestampFromDate(at), lastActivityAt: timestampFromDate(at) }));
        }
        refreshBot(botKey, at);
      }, deliverDelay);
      return create(StopRunResponseSchema, { status: queued });
    },
    async rateRun(req) {
      const run = demo.runs.find((r) => r.id === req.runId);
      if (!run) throw new ConnectError(`no run ${req.runId ?? ""}`, Code.NotFound);
      if (req.rating !== RunRating.GOOD && req.rating !== RunRating.NOT_GOOD) throw new ConnectError("rate it good or not good", Code.InvalidArgument);
      const rated = create(RunSchema, { ...run, rating: req.rating });
      if (run.rating !== req.rating) putRun(rated);
      return create(RateRunResponseSchema, { run: rated });
    },
    async previewReceiptSkill() {
      return create(PreviewReceiptSkillResponseSchema, {
        markdown: DEMO_SKILL,
        contentSha256: "demo-skill-sha",
        instructionLine: "End every run with the Run receipt skill.",
      });
    },
    // Not now and Dismiss, like the daemon: local, nothing goes to the agent.
    async snoozeInterrupt(req) {
      const r = create(SnoozeInterruptRequestSchema, req);
      const ms = r.duration ? Number(r.duration.seconds) * 1000 + Math.round(r.duration.nanos / 1e6) : NOT_NOW_DEMO_MS;
      if (ms < 5 * M || ms > 7 * D) throw new ConnectError("Snooze for 5 minutes to 7 days", Code.InvalidArgument);
      const it = setAsideTarget(r.interruptId, false);
      const until = new Date(clock().getTime() + ms);
      const next = create(InterruptSchema, { ...it, state: InterruptState.SNOOZED, snoozedUntil: timestampFromDate(until) });
      putInterrupt(next, "interrupt.snoozed");
      refreshBot(it.botKey, clock());
      // The timers reactor's part: the item comes back when the snooze ends.
      setTimeout(() => {
        const cur = demo.interrupts.find((i) => i.id === it.id);
        if (cur?.state !== InterruptState.SNOOZED || cur.snoozedUntil?.seconds !== next.snoozedUntil?.seconds) return;
        putInterrupt(create(InterruptSchema, { ...cur, state: InterruptState.OPEN, snoozedUntil: undefined }), "interrupt.updated");
        refreshBot(it.botKey, until);
      }, ms);
      return create(SnoozeInterruptResponseSchema, { interrupt: next });
    },
    async dismissInterrupt(req) {
      const r = create(DismissInterruptRequestSchema, req);
      const it = setAsideTarget(r.interruptId, r.markDutyMet);
      const at = clock();
      const next = create(InterruptSchema, {
        ...it,
        state: InterruptState.DISMISSED,
        resolution: r.markDutyMet ? "marked_met" : "dismissed",
        resolvedAt: timestampFromDate(at),
      });
      putInterrupt(next, "interrupt.cleared");
      refreshBot(it.botKey, at);
      return create(DismissInterruptResponseSchema, { interrupt: next });
    },
    async listDuties() {
      return create(ListDutiesResponseSchema, { duties: demo.duties });
    },
    // Like the daemon (internal/api/duties.go): the same checks and sentences, create_only, events.
    async upsertDuty(req) {
      const r = create(UpsertDutyRequestSchema, req);
      const d = r.duty;
      if (!d) throw new ConnectError("Send the deadline to save.", Code.InvalidArgument);
      if (!d.botKey.includes(":")) throw new ConnectError("Pick the agent the deadline is for.", Code.InvalidArgument);
      const bot = demo.bots.find((b) => b.botKey === d.botKey);
      if (!bot) throw new ConnectError(`Semper does not know the agent ${d.botKey}.`, Code.NotFound);
      if (bot.isGroup) throw new ConnectError("A deadline is for one agent, not a group chat.", Code.FailedPrecondition);
      if (bot.gone) throw new ConnectError(`This agent is gone from ${providerName(bot.provider)}, so it cannot have a deadline.`, Code.FailedPrecondition);
      const graceMs = d.grace ? durationMs(d.grace) : 15 * M;
      const lookbackMs = d.lookback ? durationMs(d.lookback) : 12 * H;
      const at = clock();
      const problem = checkDeadline({ id: d.id, name: d.name, schedule: d.schedule, timeZone: d.timeZone, graceMs, lookbackMs }, at);
      if (problem) throw new ConnectError(problem, Code.InvalidArgument);
      const existing = demo.duties.find((x) => x.id === d.id);
      if (existing && r.createOnly) throw new ConnectError(`A deadline with the id ${d.id} exists already: pick another id.`, Code.AlreadyExists);
      if (existing && existing.botKey !== d.botKey) {
        throw new ConnectError(`The id ${d.id} belongs to a deadline of another agent: pick another id.`, Code.FailedPrecondition);
      }
      const schedule = d.schedule.trim().split(/\s+/).join(" ");
      const next = create(DutySchema, {
        id: d.id,
        botKey: d.botKey,
        name: d.name.trim(),
        schedule,
        timeZone: d.timeZone,
        grace: durationFromMs(graceMs),
        lookback: durationFromMs(lookbackMs),
        expect: d.expect === DutyExpect.ANY_ACTIVITY ? DutyExpect.ANY_ACTIVITY : DutyExpect.RECEIPT_OK,
        paused: d.paused,
        recentWindows: existing?.recentWindows ?? [],
        nextDue: d.paused ? [] : previewSchedule(schedule, d.timeZone, at).nextDue.map((t) => timestampFromDate(t)),
      });
      demo.duties = existing ? demo.duties.map((x) => (x.id === next.id ? next : x)) : [...demo.duties, next];
      emit("duty.defined", { case: "duty", value: next });
      return create(UpsertDutyResponseSchema, { duty: next });
    },
    async deleteDuty(req) {
      const gone = demo.duties.find((x) => x.id === req.dutyId);
      if (!gone) throw new ConnectError(`There is no deadline with the id ${req.dutyId ?? ""}.`, Code.NotFound);
      demo.duties = demo.duties.filter((x) => x.id !== gone.id);
      const at = clock();
      for (const it of demo.interrupts) {
        if (it.kind !== InterruptKind.MISSED_DUTY || it.dutyId !== gone.id || it.state !== InterruptState.OPEN) continue;
        putInterrupt(
          create(InterruptSchema, { ...it, state: InterruptState.DISMISSED, resolution: "duty_removed", resolvedAt: timestampFromDate(at) }),
          "interrupt.cleared",
        );
      }
      // Its health may change; its last activity does not.
      const last = demo.bots.find((b) => b.botKey === gone.botKey)?.lastActivityAt;
      refreshBot(gone.botKey, last ? timestampDate(last) : at);
      emit("duty.removed", { case: "duty", value: gone });
      return create(DeleteDutyResponseSchema, {});
    },
    async previewDutySchedule(req) {
      const p = previewSchedule(req.schedule ?? "", req.timeZone ?? "", clock());
      return create(PreviewDutyScheduleResponseSchema, { nextDue: p.nextDue.map((t) => timestampFromDate(t)), description: p.description, error: p.error });
    },
    // Nothing is ever stopped in the demo.
    async allowProviderAgain() {
      throw new ConnectError("that is not stopped", Code.FailedPrecondition);
    },
    async retryProvider(req) {
      const p = providers().find((x) => x.provider === req.provider);
      if (!p) throw new ConnectError(`provider "${req.provider ?? ""}" is not running`, Code.NotFound);
      const at = timestampFromDate(clock());
      const status = create(ProviderStatusSchema, { ...p, health: ProviderHealth.OK, reason: "", lastPollAt: at, lastOkAt: at });
      if (p.provider === "hermes") hermes = status;
      else if (keyed.has(p.provider)) keyed.set(p.provider, status);
      emit("provider.updated", { case: "provider", value: status });
      return create(RetryProviderResponseSchema, { status });
    },
  };
  // Stop all, a run's asks at once, rules and the history (DECISIONS 204 to 209).
  return withControl(api, {
    keepGoingOff: () => keepGoing.allOff(),
    bots: () => demo.bots,
    interrupts: () => demo.interrupts,
    runs: () => demo.runs,
    providers: () => providers(),
    clock,
  });
}
