# Claude APIs: reference for Semper

Semper connects to Claude in three ways. **Claude Managed Agents** (provider `claude`) is a public beta API with agents, sessions, events, tool confirmations and scheduled deployments: Semper reads it and writes to it like Hermes, and shows each scheduled deployment as a routine of its agent. **Claude Code routines** (provider `claude-routines`, now called "scheduled tasks" on the web) can only be started: Semper starts a routine with the text you type and links to the session it made. **Claude Desktop's local scheduled tasks** (provider `claude-desktop`, section 10) are files on this computer: Semper reads them, read only, when the person turns them on. This page says how Semper maps them onto its nouns, what it records, and every call it makes, as Anthropic's docs show them. Section 11 lists Claude's scheduled work that no app can read.

Sources, read on 2026-11-15:

- Managed Agents: [overview](https://platform.claude.com/docs/en/managed-agents/overview), [sessions](https://platform.claude.com/docs/en/managed-agents/sessions), [session event stream](https://platform.claude.com/docs/en/managed-agents/events-and-streaming), [permission policies](https://platform.claude.com/docs/en/managed-agents/permission-policies), [scheduled deployments](https://platform.claude.com/docs/en/managed-agents/scheduled-deployments), [define your agent](https://platform.claude.com/docs/en/managed-agents/agent-setup), [reference](https://platform.claude.com/docs/en/managed-agents/reference) (event types, rate limits, branding), and the API reference pages [List Agents](https://platform.claude.com/docs/en/api/beta/agents/list), [List Sessions](https://platform.claude.com/docs/en/api/beta/sessions/list), [List Events](https://platform.claude.com/docs/en/api/beta/sessions/events/list), [Send Events](https://platform.claude.com/docs/en/api/beta/sessions/events/send), [List Deployments](https://platform.claude.com/docs/en/api/beta/deployments/list).
- Routines: [Automate work with scheduled tasks](https://code.claude.com/docs/en/routines) and [Trigger a routine through the API](https://platform.claude.com/docs/en/api/claude-code/routines-fire).
- Stop and the workspace (read again on 2026-11-15): [Interrupt the agent](https://platform.claude.com/docs/en/managed-agents/events-and-streaming#interrupt-the-agent) and the `stop_reason` table on the session event stream page, [Send Events](https://platform.claude.com/docs/en/api/beta/sessions/events/send) (`BetaManagedAgentsUserInterruptEventParams`), [List Sessions](https://platform.claude.com/docs/en/api/beta/sessions/list) (the `statuses` filter), [Start a session](https://platform.claude.com/docs/en/managed-agents/sessions) (`user.interrupt` is refused in `initial_events`: "there is no turn to stop"), and [Workspaces](https://platform.claude.com/docs/en/manage-claude/workspaces) ("Identify the workspace behind an API response").
- Deployment runs and writes (read again on 2026-11-15): [scheduled deployments](https://platform.claude.com/docs/en/managed-agents/scheduled-deployments), [List Deployment Runs](https://platform.claude.com/docs/en/api/beta/deployment_runs/list), [Run Deployment Now](https://platform.claude.com/docs/en/api/beta/deployments/run), [Pause Deployment](https://platform.claude.com/docs/en/api/beta/deployments/pause) (its answer is the full deployment object).
- How a turn ends (read again on 2026-12-28): the `stop_reason` table on the session event stream page, and in [List Events](https://platform.claude.com/docs/en/api/beta/sessions/events/list) `BetaManagedAgentsSessionStatusIdleEvent` (`stop_details` is on the event, next to `stop_reason`), `BetaManagedAgentsSessionErrorEvent` (`retry_status`) and `BetaManagedAgentsSessionStatusTerminatedEvent`.
- Claude Desktop local tasks: [Schedule recurring tasks in Claude Code Desktop](https://code.claude.com/docs/en/desktop-scheduled-tasks), [Manage sessions](https://code.claude.com/docs/en/sessions) (where transcripts live, and that their format is internal), [Explore the .claude directory](https://code.claude.com/docs/en/claude-directory).
- Claude's other scheduled work: [Schedule recurring tasks in Claude Cowork](https://support.claude.com/en/articles/13854387), [Get started with Claude in Chrome](https://support.claude.com/en/articles/12012173).
- The claude-api skill's Managed Agents notes, checked against the pages above. Where they differ, the pages win (one difference: the skill says 600 read requests a minute, the reference says 1,200).

How to read it:

- **Docs**: stated on one of the pages above. The default.
- **Inferred**: Semper's own reading, not stated anywhere. Marked each time.
- **Unverified**: not confirmed. Marked each time. A real account should check it.

No real Anthropic API was called, no agent or routine was started, and no key was used while writing this. Everything Semper does with Claude is tested against `claudemock` and `routinesmock`, fake servers built from these shapes.

## 1. How Semper maps Claude Managed Agents

DECISIONS 066 records these choices.

### 1.1 One agent is one agent

A Claude API key belongs to one workspace. Semper shows **every agent the key can list** (`GET /v1/agents`, archived ones left out) as a Semper agent under the provider `claude`. Its name is the agent's name, its title the model id, and its description the agent's description. Its scheduled deployments are its routines (1.6), shown in its Details.

### 1.2 Sessions and events: one thread, runs by silence

An agent has many sessions (Docs: "A session is an agent instance within an environment"). Semper reads **every session of the agent into its one thread**, event by event, ordered by `processed_at`:

- An entry's id is `<session id>:<event id>`, so an entry names its session. Its `seq` is `processed_at` in Unix milliseconds (Inferred: events in different sessions can share a millisecond; the engine's de-duplication by entry id and content makes a repeat harmless).
- Runs are inferred (ARCHITECTURE 8.1): a user message or an agent message opens one, 10 min of silence closes it, a receipt closes it with a report. A user message in a session a **scheduled deployment** made (the session's `deployment_id` is set) starts a run with the trigger `schedule`; every other one is `user`.
- Tool calls and results become quiet notes ("Used web_fetch", "bash failed"), never their output. Each note also carries its **step** (DECISIONS 215): the tool's name, what it touched (the first of the input's `command`, `file_path`, `path`, `url`, `query`, `pattern` and a few more, on one line, never a line that looks like a credential), and the call's id. A result names its call by `tool_use_id`, `mcp_tool_use_id` or `custom_tool_use_id` (Docs: `agent.mcp_tool_result` carries `mcp_tool_use_id`) and says whether it failed (`is_error`). The thread folds a run's steps into one line.
- `span.model_request_end` is read for its `model_usage` (Docs: `input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`): the counts add up on the open run, which shows "About 12,400 tokens" (DECISIONS 217). It is no message. The session's own `usage` and its `list_cost` are for the whole session, not a run, so Semper does not show them.
- Events that say nothing a person reads are **not recorded**: other `span.*` model request markers, `agent.thinking`, `session.usage`, `session.updated`, `session.status_running`, `session.status_rescheduled`, `session.thread_*`, `agent.thread_message_*`, `agent.thread_context_compacted`, `workflow_run.status_running` and `.status_idle`, and a `session.status_idle` whose `stop_reason` is `end_turn` or `requires_action` (the next message or the ask shows it). Every other event, known or not, is kept; one Semper does not understand is shown as "other".
- Queued user events have `processed_at: null` (Docs). Semper reads them once they have a time.
- **A turn that ended without the work fails its run**, with the reason (DECISIONS 378):

  | What Claude writes (Docs) | What Semper makes of it |
  |---|---|
  | `session.error` with `retry_status.type` `exhausted` ("This turn is dead and the session returns to idle") or `terminal` | Failed: the error's message |
  | `session.error` with `retrying` | A note. The turn goes on |
  | `session.status_idle`, `stop_reason.type` `retries_exhausted` | Failed: "Stopped after its retries ran out". After a `session.error` it adds nothing |
  | `budget_reached` | Failed: "This session reached its budget. Raise it in Claude to go on" |
  | `refusal`, with `stop_details.explanation` or null | Failed: "Claude refused this: ...", or that it did not say why |
  | `end_turn` after a `user.interrupt` | Stopped by a person: ended, not failed |
  | a `stop_reason` Semper does not know | A note, "Stopped: <its name>.". It does not guess that the turn failed |
  | `session.status_terminated` | A note, "The session ended.": Claude writes it for an archived session too. One that ends on an error has the error first |

  A tool call says nothing, so an agent at work for more than 10 min fails after its run closed for quiet. The failure then goes to the run its session last spoke in, not to another session's.
- A good end (`end_turn`) is not recorded, so Semper knows that a job works again when a run goes quiet on the agent's own words while the agent is not at work.

### 1.3 Sends: Semper's conversation

A send must land in a session. Semper talks to each agent in **one session of its own**, its "conversation":

- The conversation is a session Semper made with `title: "Semper"` and `metadata: {"semper": "conversation", "semper_nonce": <the first send's nonce>}`. Semper finds it again after a restart by listing the agent's sessions and taking the newest one with that metadata that has not ended. Nothing is kept in `config.toml`.
- A conversation Orus made before the rename to Semper (DECISIONS 070) carries `{"orus": "conversation", "orus_nonce": ...}`. Semper writes `semper` and `semper_nonce` and reads both, so the conversation and its first send are found after the update.
- The first send makes it: `POST /v1/sessions` with the agent, an environment and the message in `initial_events` (Docs: validated and persisted before the answer returns; the session starts `running`). Later sends are a `user.message` in it (`POST /v1/sessions/{id}/events`).
- **The environment** (Docs: a session needs one): the one the person chose (`semper claude connect --environment env_...`, or Settings), else the environment of the agent's newest session, else the workspace's only environment. With none of those, the send is refused with that sentence. Inferred: reusing the newest session's environment is what the person would pick.
- When the conversation ended (terminated, archived or deleted), the next send makes a new one. When Semper has not read that yet, Claude refuses the message (400, 404 or 409); Semper then reads the session once and, if it ended, starts a new conversation with the message. The refused call delivered nothing, so this is still one delivery.
- While a tool call waits for a person, the session takes only settle events and a `user.message` is a 400 (Docs). Semper refuses such a send itself: "the agent waits for your answer to a tool call first".
- **Never twice.** Neither endpoint takes an idempotency key (Docs: none is mentioned). So a send whose answer is unclear (a 5xx, a timeout, a dropped connection) is never sent again on its own. `SendStatus` looks for it: the conversation session whose metadata carries the nonce, or a `user.message` with the same text in the conversation that no other send claimed. Found: accepted. It says "not found", and the outbox sends again, only when Semper knows nothing went out: a 429, a refused key, or a connection that never opened. Anything else stays unknown, and the thread says to look before sending again.
- **Which run a send landed in.** A `user.message` in the conversation is one of Semper's sends: the normalizer marks it (`from_semper`), and the reducer joins it to the oldest send to that agent in no run yet with the same words and files (DECISIONS 184).

### 1.4 Asks: allow or deny, once

A built-in or MCP tool call that waits for a person (Docs: `always_ask`, or `auto` when the server reached no determination) is an `agent.tool_use` or `agent.mcp_tool_use` event with `evaluated_permission: "ask"`; the session goes idle with `stop_reason.type: "requires_action"` and the event's id in `stop_reason.event_ids`.

| Claude | Semper ask kind | What Semper offers | Call |
| --- | --- | --- | --- |
| a tool call with `evaluated_permission: "ask"` | `permission` | **Approve** (this call only), Deny, Deny and reply (what to change, in words) | `user.tool_confirmation` with `tool_use_id` (the event id) and `result` `allow` or `deny`; Deny and reply adds `deny_message` |

Rules:

- **Approve sends `allow` for that one call. Deny sends `deny`.** There is no other answer in the API, and no standing permission. The adapter refuses any other action before calling Claude.
- **Deny and reply** (DECISIONS 167) sends `deny` with `deny_message`: what the person typed, trimmed, never empty. Docs: "The optional `deny_message` on a deny is delivered to the agent as the rejected tool result so it can adjust its approach." A `user.message` cannot carry those words instead: while a tool call waits, the session takes only settle events (1.3), so Claude asks offer no Reply (`Capabilities.AskReplies` is false). The thread shows the deny with its first line ("Denied bash: Run it with --dry-run first").
- **Nothing is ever allowed automatically.** Reading an agent never answers an ask (tested: a read loop sends no confirmation).
- The answer quotes the session and event the person saw: the ask's `RunID` is the session id, its `RequestID` the event id. Claude refuses a confirmation for an event that does not wait (400, Docs); Semper shows that as refused, nothing changed.
- **No deadline.** Claude waits for a confirmation as long as it takes (Docs give no timeout), so the ask shows none and never expires. The engine used to give a resolvable ask a 30 min deadline for sorting; it no longer does for shared permission and choice asks (DECISIONS 066).
- How an ask ended: a `user.tool_confirmation` for it (allowed or denied, by Semper or anyone else), else a tool result for it (Inferred: it ran, so someone allowed it), else the session ended (`ended`).
- Calls the server decided itself are notes, never shown as your decision: `auto` allowed ("Used read. Approved by Claude's auto mode."), a call the agent's own `always_allow` rule let through (`evaluation.type` `always_allow`: "Used web_fetch. Allowed by this agent's rule in Claude."; normalizer version 6, DECISIONS 205), `auto` denied as high risk ("Claude's auto mode blocked bash as high risk. It did not run."), and a tool that is not on ("Claude did not run write: the tool is not turned on for this agent.").
- **The agent's standing rules** (DECISIONS 205) are read from the agent record Semper already reads (`GET /v1/agents`), never written: each `tools[]` entry's `default_config.permission_policy.type` and its `configs[]` (`name`, `permission_policy`, `enabled`). Docs: the built-in toolset (`agent_toolset_*`) defaults to `always_allow`, an MCP toolset to `always_ask`; `auto` lets the server decide. Settings, Rules shows them per agent, with the default marked; a type Semper does not know is shown as itself. A session can set its own rules; Semper shows the agent's and says so.
- A **custom tool** call waits for the person's own app (`user.custom_tool_result`); Semper cannot answer it and shows a note.
- Semper answers every ask it shows, so Claude asks offer no hand-off (`Capabilities.DeepLinks` is false). The ask still has "Open in Claude" (1.7).

### 1.5 Live status

Each roster read lists the workspace's 100 newest sessions (`GET /v1/sessions?limit=100`). An agent is **running** while one of its sessions is `running` or `rescheduling`, and **waits for you** while a tool call Semper read is still waiting. The sessions' status, update time and token use make the change detector (`newestEntryId`). Inferred: a session's `usage` tokens or `updated_at` change whenever something happens in it.

### 1.6 Scheduled deployments are routines

DECISIONS 086 records these choices.

**What a deployment is** (Docs): it "binds the agent to everything needed to run it autonomously: an environment, credentials, initial events, and an optional schedule". `status` is `active` or `paused`; an archived one reports `active` with `archived_at` set. `paused_reason` is `{"type":"manual"}` after the pause endpoint, or `{"type":"error","error":{"type":...}}` when a failed run paused it. `schedule` is null for a deployment that runs only when started; otherwise it has `expression`, `timezone`, `last_run_at` ("Manual runs do not update this") and `upcoming_runs_at` (up to 5).

**What Semper shows.** Each deployment that is not archived is a routine of its agent, in the agent's Details: its name, what it asks (its first `user.message`, or the outcome it defines), the schedule in words with its zone, on or paused (and why, when Claude paused it), the next run (the first of `upcoming_runs_at`, only while on), and its last 5 runs. A key that cannot list deployments shows none.

**Runs** (Docs: "Each attempt generates a deployment run record"; "Exactly one of `session_id` or `error` is non-null"). Semper reads `GET /v1/deployment_runs` for the whole workspace with the roster, at most once a minute: the first read asks for `created_at[gte]` 7 days back, later reads for `created_at[gt]` the newest run seen. The docs do not say the list's order, so Semper sorts by `created_at` itself and keeps the newest 5 per deployment. A run with a session is "started": its session's events are already in the agent's thread (1.2), and the run links to the Semper run they belong to (the engine links them once it read the session, whichever comes first). A run with an error is "could not start", with the error in words (`session_rate_limited_error` is "Claude was asked for too many sessions at once and skipped this run"; an unknown type keeps Claude's message). The trigger is `schedule` or `manual` ("Started by hand").

**Run now, Pause and Resume.** Each is one click, held for the Undo window from Settings (DECISIONS 041), then recorded as a command and delivered once by the outbox: a `routine` verb, the same `ActOnRoutine` and Routines section every provider's routines use (DECISIONS 089). Semper offers Run now always (Docs: "Manual runs through the `run` endpoint are still allowed while paused"), Pause while on and scheduled, Resume while paused. It refuses anything else before calling Claude.

- Run now has no idempotency key (Docs mention none). An unclear answer (5xx, a timeout, a lost connection, a restart mid-call) ends as unknown and is never sent again: "Check in Claude before trying again".
- A refusal changed nothing and says why: 404 ("Claude no longer has this deployment"), another 4xx with Claude's message, 429 ("try again in a minute"). A 401 or 403 is the key refused.
- Run now answers a deployment run (Docs). When it carries an `error`, Claude recorded the run as failed: Semper says "Claude could not start it: ..." and nothing ran.
- After any action the next roster read reads the runs again at once, so the new state shows within seconds.
- The dev guardrail (DECISIONS 016) applies: a dev build acts only on agents in `SEMPER_DEV_SEND_BOTS`.

**Open in Claude.** A deployment's link is the Console's deployments page, `https://platform.claude.com/workspaces/default/deployments`, which the scheduled deployments docs link, in the workspace the person gave at connect (1.7).

### 1.7 "Open in Claude" and the workspace

The Console's session viewer is at `https://platform.claude.com/workspaces/{workspace}/sessions/{session_id}`, with `?event={event_id}` to jump to an event (claude-api skill notes; the session response has no workspace field). An ask's "Open in Claude" opens its session there, at its event. Anthropic documents no Console page for an agent, so the agent's own top bar has no hand-off. DECISIONS 103 records these choices.

- **Which workspace.** `{workspace}` is `default` for the Default workspace, else the workspace's id (claude-api skill notes: "substitute the workspace's ID (visible in the Console URL bar)"; Docs: "Workspace identifiers use the `wrkspc_` prefix"). A `default` link to a session in another workspace lands on "Session not found". So the person may give the key's workspace at connect: `semper claude connect --workspace wrkspc_...`, or Workspace (optional) in Settings, Connections. Semper takes the id, or any Console address inside the workspace (`https://platform.claude.com/workspaces/<id>/...`, from which it keeps only the id). Empty or `default` is the Default workspace. It is kept as `workspace_id` under `[claude]` in config.toml and shown on the provider's status (`ProviderStatus.workspace_id`).
- **Checked at connect.** Docs: every answer that passed authentication carries `anthropic-workspace-id`, "the `wrkspc_`-prefixed ID of the workspace that the request's API key or access token resolved to, including when that workspace is the Default Workspace". Connect compares it with the id the person gave and refuses a mismatch with both ids: "This key belongs to the workspace wrkspc_X, not wrkspc_Y." Without the header, nothing is checked.
- **Not filled in on its own.** The header cannot say whether the key's workspace is the Default one, whose Console path is `default`, so Semper does not take the workspace from it unasked.
- Every Console link (an ask's session, a deployment's page) goes to the workspace given, else `default`. Only a `wrkspc_` id ever goes into the path; anything else falls back to `default`, in the daemon and in the app.
- Unverified: that the Console's path takes the workspace id for a workspace other than Default (the skill notes say so; no Anthropic page shows such a URL).

### 1.8 Stop

DECISIONS 102 records these choices. Stop sits in the thread's top bar while a Claude agent works: one click, the Undo window, a `stop` command input delivered once by the outbox as an `action` row, never sent again when the outcome is unclear.

**What Anthropic documents.** "Send a `user.interrupt` event to stop the agent while it runs" (session event stream). The event is `{"type":"user.interrupt"}` with an optional `session_thread_id`: "If absent, interrupts every non-archived thread in a multiagent session (or the primary alone in a single-agent session)" (Send Events). "The call returns as soon as the events are queued"; until the agent applies it, its `processed_at` stays null and the session stays `running`; then "the `user.interrupt` event appears on the stream, and the interrupted turn ends with a `session.status_idle` event" whose `stop_reason.type` is `end_turn`. "If workflow runs are open, the interrupt ends none of them." No idempotency key is mentioned.

**What Semper does.**

- An agent's one thread shows all its sessions (1.2), so Stop stops each session that works now: Semper lists `GET /v1/sessions?agent_id=…&statuses=running&statuses=rescheduling&limit=100`, checks the agent and the status again itself, and sends `{"events":[{"type":"user.interrupt"}]}` once to each, with no `session_thread_id`. Inferred: stopping all of them is what the person means, as the agent shows as working while any of them runs (1.5).
- None works: nothing is sent and the line says "Nothing was running."
- The list could not be read: nothing is sent, refused in words ("Claude did not say which of the agent's sessions work, so Semper stopped nothing").
- An interrupt Claude refused (404, another 4xx, 429) or a connection that never opened changed nothing: refused, in Claude's words. A refused key is the key refused. A 5xx, a timeout or a lost answer may have landed: unknown, never sent again ("Check in Claude before trying again"), and no further session is interrupted in that click.
- Claude's normalizer (version 2) marks a `user.interrupt` Semper read as the end of the turn (`fact.TurnEnded`, DECISIONS 096), so the run closes when the interrupt is read instead of after 10 min of quiet. The thread shows "Stopped." After Stop the outbox reads the roster again at once, so the agent's light stops saying it works within seconds.
- The dev guardrail (DECISIONS 016) applies, as for every write.
- `claudemock` takes `user.interrupt` (it applies it at once: the pending reply is dropped and the turn ends with `end_turn`), honors `statuses`, and a message that mentions "research" keeps a demo agent working for 10 minutes, so Stop can be tried.

### 1.9 What Semper does not do with Managed Agents yet

- No SSE stream: polling only, which reconciles anyway (Docs: the stream has no replay).
- No interrupt of one thread only, outcomes, the Files API, session titles, budgets, or multiagent thread streams. Files go with a message as base64 blocks (1.10).
- No webhooks: they need a public HTTPS endpoint.
- Deployment create, update and archive (1.6 covers Run now, pause and unpause).
- `system.message`, `user.define_outcome` and `user.custom_tool_result` are shown when present, never sent.

### 1.10 Files with a message (Docs; DECISIONS 135)

Send Events (read 2026-11-16) takes, in a `user.message`'s `content`: `text` blocks (at least one character), `image` blocks whose `source` is `base64` (`media_type` image/png, image/jpeg, image/gif or image/webp, and `data`), `url` or `file` (a Files API id), and `document` blocks whose `source` is `base64` (application/pdf), `text` (`media_type` text/plain and the text), `url` or `file`, with an optional `title` and `context`. The answer echoes the event with its blocks.

What Semper does:

- A send with files is a `user.message` with the text block (only when there is text), then one block per file: an image as `image` with base64; a PDF as `document` with base64 and the file's name as `title`; a text file (.txt, .md, .csv, .json) as `document` with a `text` source, `text/plain`, and its name as `title`. Limits: images up to 3.75 MiB (5 MB once in base64, the Messages API's cap), documents up to 10 MiB, 10 files and 20 MiB a message, inside the 32 MB request (Inferred: the Messages API's limits hold for Managed Agents; Unverified until a real account takes one).
- In the entry Semper records, each `image` and `document` block of a `user.message` keeps everything but its bytes: `data` is emptied and `semper_sha256` (the SHA-256 of the bytes, hex) and `semper_bytes` (their length) are added. The normalizer turns each block into an attachment of the message by that id, type, size and title; the thread shows an image Semper sent from its own folder by that id. A block sent by `url` or `file` id shows as a row with no id.
- A send whose answer was lost is found by its text and its files' ids together (`messageKey`), so the same words with another screenshot are another message.
- Unverified: whether Claude's events list returns the base64 `data` as sent, or something else; Semper hashes whatever bytes it gets, and a block with none shows without an id.

## 2. What Semper records

Inputs are the source of truth (DECISIONS 004). Both shapes below are Semper's; Claude's own record sits untouched inside, except the bytes of a user message's images and documents (1.10).

### 2.1 A Managed Agents entry

```json
{"kind":"event","id":"sesn_01...:sevt_01...","seq":1794734001000,
 "session":{"id":"sesn_01...","title":"Semper","deployment_id":"depl_01...","via":"semper"},
 "tool":"bash",
 "ask":"pending",
 "event":{ ...one event of GET /v1/sessions/{id}/events, untouched... }}
```

`title` and `deployment_id` only when set; `via` is `"semper"` for Semper's conversation; `tool` is the tool name a result or a confirmation refers to, when Semper read the call; `ask` only on a tool call that waits for a person: `pending`, `allowed`, `denied` or `ended`. A new `ask` is a new version of the same entry.

The normalizer is `internal/provider/claude/normalize` (version 7: version 2 ends a turn on an interrupt, version 3 makes a user message's images and documents its attachments, version 7 fails a turn that ended without the work and names the deployment a session is from), with fixtures in `testdata/fixtures/claude` and golden facts in `testdata/golden/claude-normalize`.

### 2.2 A routine entry

Two entries per start, the text and Claude's answer:

```json
{"kind":"prompt","id":"<nonce>:prompt","routine":"trig_01...","at_ms":1794730500250,"text":"Sentry alert SEN-4521 fired."}
{"kind":"fired","id":"<nonce>:fired","routine":"trig_01...","at_ms":1794730501250,
 "response":{"type":"routine_fire","claude_code_session_id":"session_01...","claude_code_session_url":"https://claude.ai/code/session_01..."}}
```

The answer becomes a message: "Started a Claude Code session. Semper cannot read its output, so follow it in Claude: [Open in Claude](<url>)". The link is shown only when it is `https://claude.ai/code/...`. The normalizer is `internal/provider/routines/normalize` (version 1), with fixtures in `testdata/fixtures/claude-routines` and golden facts in `testdata/golden/claude-routines-normalize`. Inferred: the record lives in the adapter until the next read stores it; a crash between the start and that read loses the record, not the start (the outbox knows it was accepted).

## 3. Connection, auth and network policy

### 3.1 Headers (Docs)

| | Managed Agents | Routines |
| --- | --- | --- |
| Auth | `x-api-key: <Claude API key>` (Docs: `x-api-key` or `Authorization: Bearer`) | `Authorization: Bearer <routine token>` (`sk-ant-oat01-...`) |
| `anthropic-version` | `2026-10-21` | `2026-10-21` (Docs: every version from `2023-06-01` works the same) |
| `anthropic-beta` | `managed-agents-2026-04-01`, required | `experimental-cc-routine-2026-04-01`: Docs say the endpoint takes calls with and without it. Semper sends it, so a later dated version is a choice |
| `content-type` | `application/json` with a body | same |

### 3.2 Semper's policy (DECISIONS 065)

- `internal/provider/claudeapi` is the one client for both. A key or a token goes **only to `https://api.anthropic.com` on port 443**: never plain http, another host, another port, user info in the URL, or a redirect (handed back and refused). The base URL is checked when a client is made and every request again before it is sent. Loopback is allowed only through a field set in code, for tests and the demo.
- A routine is added by its fire URL, which must be `https://api.anthropic.com/v1/claude_code/routines/trig_.../fire` exactly (no query, fragment, user info or extra path), or by its bare `trig_` id. Semper keeps only the id and builds the request from the fixed base, so the token never goes to the URL the person pasted.
- Semper calls the API directly over HTTP, not through the Anthropic Go SDK: the SDK needs a newer Go than this repo's 1.22 (DECISIONS 021), would be a new dependency, and Semper must own redirects and the host check (DECISIONS 065).

### 3.3 Keys and tokens

- The Claude API key lives only in the OS keychain (service `semper`, item `claude-api-key`); each routine's token in `claude-routine-token:<trig id>`. All are registered for redaction and never reach a log, an error, an answer or `config.toml`.
- `config.toml` keeps `[claude] connected = true`, the chosen `environment_id` and `workspace_id` (1.7), and `[[claude_routines.routines]]` with each routine's id and name.
- `semper claude connect` and `semper claude routine add` read the secret from standard input, never a flag. Settings sends it once through `ConnectProvider`, which never returns it.
- A refused API key is `auth.expired` for `claude`: the card says to connect again. A routine token is per routine, so a refused one refuses that start only, in words, and the provider stays fine.

## 4. Calls Semper makes to Managed Agents (Docs)

| Call | When | Notes |
| --- | --- | --- |
| `GET /v1/agents?limit=…` | connect (`limit=1`, checks the key, and the workspace against the `anthropic-workspace-id` header, 1.7), every roster read | `page`/`next_page` cursor; limit default 20, max 100. Semper pages at most 10 times |
| `GET /v1/sessions?limit=100` | every roster read | workspace-wide, newest first by `created_at` (`order` default `desc`). Each session: `id`, `status` (`idle`, `running`, `rescheduling`, `terminated`), `title`, `agent`, `environment_id`, `metadata`, `deployment_id`, `created_at`, `updated_at`, `archived_at`, `usage`. Limit max unverified |
| `GET /v1/sessions?agent_id=…&limit=20` | every fetch of an agent; on a send, to find Semper's conversation | `agent_id` filter (Docs). A backfill pages on while sessions are newer than the window |
| `GET /v1/sessions/{id}` | Semper's conversation and sessions with an open ask, when not in the list | 404 means deleted |
| `GET /v1/sessions/{id}/events?order=desc&limit=…` | a session whose signature changed | Docs: `order` by `processed_at`, default `asc`; `page`/`next_page`; `created_at[gt|gte|lt|lte]` and `types` filters exist (Semper uses neither). Limit max not documented: Semper asks for at most 200 |
| `POST /v1/sessions` | a send with no conversation | `agent`, `environment_id`, `title`, `metadata`, `initial_events` (one `user.message`). Answers the session |
| `POST /v1/sessions/{id}/events` | a send; an answer; Stop | `{"events":[{"type":"user.message","content":[{"type":"text","text":…}, …one image or document block per file (1.10)]}]}`, `{"events":[{"type":"user.tool_confirmation","tool_use_id":"sevt_…","result":"allow"}]}` or `{"events":[{"type":"user.interrupt"}]}` (1.8). Answers `{"data":[…the events with ids…]}`; a queued interrupt has `processed_at: null` |
| `GET /v1/sessions?agent_id=…&statuses=running&statuses=rescheduling&limit=100` | Stop, before any interrupt | `statuses` repeats to match any of them (Docs). Semper checks the agent and the status again |
| `GET /v1/environments?limit=100` | a first send when the agent has no session and no environment was chosen | Semper counts the ones not archived |
| `GET /v1/deployments?limit=100` | every roster read | Docs: `agent_id`, `status`, `include_archived` filters; each has `name`, `description`, `agent`, `status`, `paused_reason`, `schedule` (`expression`, `timezone`, `last_run_at`, `upcoming_runs_at`), `initial_events`, `archived_at` |
| `GET /v1/deployment_runs?limit=100&created_at[gte\|gt]=…` | with the roster, at most once a minute, and right after an action | Docs: `deployment_id`, `has_error`, `trigger_type`, `created_at[gt\|gte\|lt\|lte]` filters; limit default 20, max 1,000; `page`/`next_page`. Each run: `id` (`drun_`), `deployment_id`, `session_id` or `error` (`type`, `message`), `trigger_context` (`schedule` with `scheduled_at`, or `manual`), `agent`, `created_at`. Order not documented: Semper sorts. A key that cannot list them shows no runs |
| `POST /v1/deployments/{id}/run` | Run now, one click | No body. Answers a deployment run. Allowed while paused (Docs). No idempotency key |
| `POST /v1/deployments/{id}/pause`, `/unpause` | Pause, Resume, one click each | No body. Answers the deployment. Pause sets `paused_reason` to `manual`; unpause resumes "from the next scheduled occurrence. Missed triggers are not backfilled" |

**Errors** (Docs): `{"type":"error","error":{"type","message"},"request_id"}`. Semper maps 401 and 403 to the key refused, 429 to rate limited (with `retry-after`), 5xx and 529 to unavailable (the poller backs off and shows degraded after 3 failures), and a 4xx on a send or an answer to refused, in words, with nothing changed.

**Rate limits** (Docs, reference): 300 create and 1,200 read requests a minute per organization. Semper reads about 3 calls per roster read (every 15 s), one deployment runs read a minute, plus one or two per changed session.

## 5. Calls Semper does not make (yet)

- `GET /v1/sessions/{id}/events/stream` (SSE), thread streams, webhooks.
- `POST /v1/sessions/{id}/events` with `user.define_outcome`, `user.custom_tool_result` or `system.message`, or a `user.interrupt` with `session_thread_id`.
- Session update, archive and delete; agent create, update and archive; environments, vaults, memory stores, files, skills.
- Deployment create, update and archive; `GET /v1/deployment_runs/{id}`.

## 6. Claude Code routines

DECISIONS 067 records these choices.

### 6.1 What a routine is (Docs)

"A saved Claude Code configuration: a prompt, one or more repositories, and a set of connectors", run in Anthropic's cloud on a schedule, an API call or a GitHub event. The web now calls them **scheduled tasks**, "formerly routines"; the API keeps the old name. Research preview: "Behavior, limits, and the API surface may change." Plans: Pro, Max, Ultra, Team and Enterprise, with Claude Code on the web. The fire endpoint "is available to claude.ai users only and is not part of the Claude Platform API surface". There is **no SDK support**.

### 6.2 The one call: start (Docs)

`POST https://api.anthropic.com/v1/claude_code/routines/{routine_id}/fire`

- `routine_id` is prefixed `trig_`. The web shows the full fire URL and generates the token (`sk-ant-oat01-...`), shown once. One token per routine, which can only start that routine: "no read access".
- Body: `{"text": "..."}`, optional, at most 65,536 characters, passed to the routine "alongside its saved prompt" as a literal string. Claude wraps it in a `<routine-fire-payload>` block labeled as untrusted data, so a routine acts on it only when its saved prompt says to. Semper omits the body when the text is empty.
- Answer: **200** `{"type":"routine_fire","claude_code_session_id":"session_01...","claude_code_session_url":"https://claude.ai/code/session_01..."}`. It returns once the session is created; it does not wait for the run.
- **"There is no idempotency key. If a webhook caller retries, the endpoint creates multiple sessions."**

### 6.3 What Semper does

- Each routine the person adds is one Semper agent, `claude-routines:<trig id>`, with the name they gave it and the title "Claude Code routine". Its composer starts the routine with the typed text.
- Semper records each start and Claude's answer (2.2), and the thread links to the session: "Open in Claude". The agent's own "Open in Claude" goes to `https://claude.ai/code/routines`, where the person manages routines and their runs.
- Semper says plainly what it cannot do: in the agent's description, in Settings ("Semper starts them with what you type. Claude Code has no API to read what they did."), and in each start's message. A routine is never shown running, waiting or broken: nothing Semper reads can fail.
- Semper cannot check a token without starting the routine, so adding one sends nothing; the first send tells.
- **Never twice**: an unclear start (5xx, a timeout, a lost answer) stays unknown and is never sent again. Only a connection that never opened is sent again. A kept-alive connection that breaks is unknown: the server may have the start.

### 6.4 Refusals (Docs), in Semper's words

| Claude | Semper says |
| --- | --- |
| 400, paused | "this routine is paused in Claude Code. Turn it back on at claude.ai/code/routines, then send again" |
| 400, other (text too long, version) | "the routine did not start: …" |
| 401 | "this routine's token was refused. Make a new token for it at claude.ai/code/routines, then add the routine again in Semper" |
| 403 | "this Claude account cannot start routines through the API" |
| 404 | "this routine is gone: Claude Code does not know this routine any more…" |
| 429 (`Retry-After`) | "this routine reached its hourly limit of starts. Claude takes more in about N min. Send it again then" |
| 500, 503 (this endpoint answers 503, not 529) | unknown, never resent |

None of them is retried on its own.

### 6.5 Limits (Docs)

Each routine takes 30 starts an hour (shared with Run now and one-off re-arms); each account 100 API starts an hour across routines. Runs draw on the person's Claude Code subscription usage.

### 6.6 What no API offers (Docs)

Listing routines, reading a run's output or status, answering a run's permission prompts, and managing tokens: all on the web only.

## 7. Verified and inferred, in one place

Verified in the docs: everything marked Docs above, including every endpoint, header, beta flag, body and answer Semper uses.

Inferred by Semper, not stated by Anthropic:

- That a session's `updated_at` or `usage` changes whenever something happens in it (1.5), which Semper uses to skip unchanged sessions. If not, an idle session's new events still show at the 10 min sweep or when the agent is on screen.
- That a tool result for a call that waited means someone allowed it (1.4).
- That the newest session's environment is right for Semper's conversation (1.3).
- That `processed_at` in milliseconds orders events well enough across sessions (1.2).
- That matching a `user.message` by its exact text finds a send whose answer was lost (1.3).
- That a deployment run's session is the one whose entry ids start with its `session_id`, and that the first Semper run among them is the run to link (1.6). The docs say the run carries the session; the link is Semper's.
- That Stop should interrupt every session of the agent that works, not only Semper's own conversation (1.8).
- Claude Desktop: which session ran which local task (10.2). Every such run is marked inferred.

Unverified, for a real account to check:

- That the real API answers exactly like `claudemock` for a full send, confirmation and reply (the mock follows the docs, not a recording).
- The largest `limit` the sessions and events lists take (Semper asks for 100 and 200).
- Where `processed_at: null` events sort in `order=desc`.
- The Console path for a non-Default workspace: Semper puts the workspace id there (1.7).
- That an interrupt is taken by a `rescheduling` session, and what a real interrupt answers for a session that just went idle (Semper reads 4xx as refused).
- That the real List Sessions honors `statuses` (Semper checks the status again, so a list that ignores it interrupts nothing that is idle).
- `mcp_server_name` as the field that names an MCP tool's server on `agent.mcp_tool_use` (Semper shows it when present).
- That a real session's events list carries `span.model_request_end` with `model_usage`, as the docs' event reference shows (the mock sends it; a session without it shows no tokens, quietly).
- That a routine token works with `anthropic-version: 2026-10-21` and the beta header together (the docs say each is accepted).
- The order of `GET /v1/deployment_runs` (Semper does not depend on it), and whether the `created_at` filters take fractional seconds (Semper sends RFC 3339 with them after the first read).
- What a real Run now answers when the environment is archived: a 200 with `error` (as the docs' example shows) or a 4xx. Semper handles both as "could not start".
- Claude Desktop: what a scheduled run's first message looks like on disk (10.2).

## 8. What a live test needs

- **Managed Agents:** a Claude API key (Claude Console, Settings, API keys) for a workspace with Managed Agents, at least one agent whose tools use `always_ask` (bash, say), one environment (or its id for `--environment`), and your own go to send one prompt to that agent. Then: `semper claude connect`, `semper claude status`, `semper serve`, send a prompt that runs bash, Approve, and look at the session in the Console.
- **Routines:** one routine on claude.ai/code/routines with an API trigger: its fire URL and token (shown once), and your own go to start it once. Then `semper claude routine add --name "..." <fire URL>`, send a message, and open the session from the thread.
- **Deployments as routines:** one scheduled deployment in the connected workspace. Its routine shows in the agent's Details (reads only). Run now, Pause and Resume each act for real, and need the agent's id in `SEMPER_DEV_SEND_BOTS` on a dev build.
- **Stop:** send one prompt that keeps an agent busy (a long research question) and press Stop once. Then check that the session shows the interrupt in the Console and that the thread says "Stopped."
- **Workspace:** if the key is not in the Default workspace, its id from the Console's address bar (`--workspace`). Connect checks it against the key with a read; then an ask's "Open in Claude" should open the session, not "Session not found".
- **Claude Desktop local tasks:** Claude Desktop 1.1.5368 or later with at least one local task that ran. Turn on "Claude Desktop local tasks" in Settings, Connections (reads only). Check that each run in the task's Details is the right session.
- The dev guardrail applies (DECISIONS 016): allow the agent's or routine's id in `SEMPER_DEV_SEND_BOTS`, or use the installed app.

## 9. Open questions

1. Managed Agents: should Semper show each session as its own thread instead of one thread per agent? One thread keeps the sidebar to agents; deployments that run every hour could crowd it.
2. Should Semper open the event stream while a session it sends to is running, to show replies faster than polling?
3. Deployments: Run now, pause and unpause are built (1.6). None has run on a real account yet.
4. Answered: Stop is built (1.8). It has not run on a real account yet.
5. Routines: the web shows each routine's past runs. Should Semper show "last started from Semper" only, or ask Anthropic for a read API?
6. Answered: the workspace id is asked for, optionally, at connect, and checked against the key (1.7).

## 10. Claude Desktop local scheduled tasks (read only)

DECISIONS 087 records these choices. The provider is `claude-desktop`, off until the person turns it on in Settings, Connections.

### 10.1 What Anthropic documents

- A local task "runs on your machine with direct access to your files and tools, but only fires while the app is open and your computer is awake". Desktop "starts a fresh session when a task is due".
- Its file: `~/.claude/scheduled-tasks/<task-name>/SKILL.md`, or under `CLAUDE_CONFIG_DIR` when set. "The file uses YAML frontmatter for `name` and `description`, with the prompt as the body." The folder name is the task's name in lowercase kebab-case, unique. "Schedule, folder, and enabled state are not in this file."
- A deleted task's folder "stays on disk"; its sessions are archived, not deleted.
- Transcripts: "`~/.claude/projects/<project>/<session-id>.jsonl`, where `<project>` is your working directory path with non-alphanumeric characters replaced by `-`". "The entry format is internal to Claude Code and changes between versions, so scripts that parse these files directly can break on any release." Transcripts age out after `cleanupPeriodDays` (default 30).
- Starting a task: Run now on its detail page in Claude Desktop, or ask Claude in a Desktop session. No documented address opens Claude Desktop, its Scheduled page or a session from outside.

### 10.2 What Semper does

- **Reads only.** The adapter gets Claude's folder as a Go `fs.FS` (`os.DirFS`), which has no way to write; a test runs it on a read-only copy and checks every file is byte for byte the same. The folder is `dir` under `[claude_desktop]` in config.toml, else `CLAUDE_CONFIG_DIR`, else `~/.claude`. Turning it on stores only `enabled = true`.
- **One agent per task.** Its id is the folder name (plain names only), its name the frontmatter's `name`, its title "Claude Desktop local task", its description the frontmatter's `description`. Its one routine is itself: what it asks (the body), "Set in Claude Desktop" for the schedule, its state "on or off in Claude Desktop" (the file does not say), and no actions.
- **Runs, inferred.** Semper looks at session files changed in the last 30 days, newest first, at most 3,000, and reads each one's first 64 KiB once (again only when its size or time changes) to find its first user message. A session is a task's run when that message names the task's file (`scheduled-tasks/<name>/`), invokes it as a command (`/<name>`), or holds the task's prompt (whitespace folded; a prompt shorter than 20 characters must match exactly). Inferred: the docs do not say how a run's session names its task. Every such run is marked inferred, and the Details panel says how Semper matched them.
- **The thread** is the matched sessions' lines, oldest first, with ids `<session>:<uuid>` and seq the line's time (made to grow within a session). The first user message is a scheduled start; a later one is the person answering in Claude Desktop.
- **A tolerant reader.** A line Semper does not know is kept as "other" (over 16 KiB, only its type and size); a line it cannot read is kept as "unreadable", without its content; nothing crashes (fuzzed). Claude Code's own records are left out: `api-request*`, `session-owner` (it names the account), titles, queue and history bookkeeping, subagent lines. Of user and assistant lines Semper keeps only message text, tool names and whether a tool failed: tool input, tool output and thinking are never copied, because a transcript holds file contents and command output (Docs: "Anything that passes through a tool is written to a transcript").
- **Cannot start.** A send is refused in words, and the composer is replaced by: "Claude Desktop starts this task on its own, while the app is open. Semper cannot start it or write to it. To run it now, open Claude Desktop, then Code, then Scheduled." The routine links to Anthropic's page on managing local tasks instead of a made-up deep link.

### 10.3 A Claude Desktop entry

```json
{"kind":"line","id":"<session>:<uuid>","seq":1794729600000,"at_ms":1794729600000,
 "task":"daily-review","session":"<session>","match":"path|command|prompt","first":true,"tool":"Bash",
 "line":{ ...what Semper keeps of the line... }}
```

`first` only on the session's first user message, `tool` only on a failed tool result. The normalizer is `internal/provider/claudedesktop/normalize` (version 1).

## 11. Claude's scheduled work no app can read

Cowork scheduled tasks, scheduled tasks made in claude.ai chat (now one experience with Cowork), and Claude in Chrome's scheduled shortcuts have no API, export or webhook (research 2026-11-15; the help pages above mention none). Semper never calls private claude.ai endpoints and never reads Claude Desktop's private app storage: Anthropic's terms rule both out. Settings, Connections shows one row for each: "Claude has no way for other apps to read these yet", where to find them, and a link (`https://claude.ai/` for Cowork and chat: the docs give no direct address for the Scheduled page; the Claude in Chrome help page for shortcuts). DECISIONS 088. Claude Duet connects through the Semper connector instead (`CONNECTOR.md`).
