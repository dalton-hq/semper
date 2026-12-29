# Hermes Agent API: reference for Semper

Hermes Agent (Nous Research, MIT) runs on the user's computer or on a server. With `API_SERVER_ENABLED=true` its gateway serves an HTTP API on `127.0.0.1:8642`; Semper reaches a Hermes on another machine over https only, through a proxy in front of it (section 3.4). This page says how Semper maps Hermes onto its nouns (section 1), what Semper records (section 2), and every call Semper makes, as the source shows it (sections 3 to 5).

Sources, read on 2026-11-15:

- The docs at [hermes-agent.nousresearch.com](https://hermes-agent.nousresearch.com/docs/user-guide/features/api-server), mainly `user-guide/features/api-server.md`, `user-guide/security.md`, `user-guide/profiles.md`.
- The source at [NousResearch/hermes-agent](https://github.com/NousResearch/hermes-agent), commit `fd8a6c41ace59b476193c61002ce6a86d667b18a`. Links below are relative to `https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/`. The API server is `gateway/platforms/api_server*.py`.

How to read it:

- **Source**: confirmed in the code at that commit. The default.
- **Docs**: the docs say it and the code agrees, or the code was not checked.
- **Inferred**: Semper's own reading, not stated anywhere. Marked each time.
- **Unverified**: not confirmed. Marked each time. A real install should check it.

No real Hermes was called and no prompt was sent to a real agent while writing this. Everything Semper does with Hermes is tested against `hermesmock`, a fake server built from these shapes. A live test on one Mac (2026-11-15, Hermes v0.18.0) confirmed reads, a send and an approval round trip; what it showed is marked "seen live".

Hermes has two execution modes. A real `hermes gateway` always builds a session authority ([gateway/run_bootstrap.py#L836-L842](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/run_bootstrap.py#L836-L842), [gateway/run_runtime.py#L196-L202](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/run_runtime.py#L196-L202)), so its API answers in the **canonical** shapes. The older **legacy** shapes appear only without an authority (tests, embedded uses). Semper targets canonical and keeps anything else raw.

## 1. How Semper maps Hermes

DECISIONS 058 records these choices.

### 1.1 One profile is one agent

A Hermes profile is a separate agent: its own home, `state.db`, sessions, cron, gateway and `API_SERVER_KEY` (`user-guide/profiles.md`). Semper shows **one agent per connected profile**.

- One connection is one base URL and that profile's key. The default profile is unprefixed (`http://127.0.0.1:8642`). With `gateway.multiplex_profiles` on, a named profile is `/p/<name>` on the same listener, and it needs **its own** key (section 3.2). A profile on its own port is just another base URL.
- No API call lists profiles (section 5). Semper learns a profile's name from `GET /v1/models`: the model id is the profile name, or `hermes-agent` for the default profile (section 4.2). That id becomes the agent's id when the profile is connected and stays fixed in `config.toml`; the name shown follows `/v1/models` ("Hermes" for `hermes-agent`).
- Several profiles can be connected; each is its own agent under the provider `hermes`.

### 1.2 Sessions and messages: a chat each, runs by silence

A profile has many sessions: CLI, Telegram and other chats, cron jobs, API runs. `GET /api/sessions` lists all of them (section 4.3). Semper reads all of them, in message order, and shows **each session as a chat of its own** under the agent (DECISIONS 334): its title is the session's, else your first line. Hermes opens a new session for every run of a scheduled job, so a job's sessions are one chat, by the job's name (`job:<name>`). Until Hermes has named the session of a job, its run is a chat of its own; it moves when the name comes.

- A message id is one autoincrement counter for the whole profile's `state.db` (section 4.4), so it orders messages across sessions and is the cursor (`seq`).
- Each entry keeps its session's id, source and title. The thread says where a message came from with a quiet "via Telegram", "via CLI" or "via cron" on the first message of a run from that surface (DECISIONS 100). Semper's own session says nothing: those are your messages from Semper.
- Runs are inferred (ARCHITECTURE 8.1): a user message or an agent message opens one, a receipt closes it with a report. Hermes also says when a turn is over: the agent's last row of a turn has `finish_reason: "stop"`, rows in the middle say `tool_calls` (seen live, 2026-11-15), and a failed turn is a `failed_turn` row. Either closes the run at once as settled, unless it waits on you (DECISIONS 096). Otherwise 10 min of silence closes it. A user message in a `cron` session starts a run with the trigger `event` (a scheduled job); every other user message is `user`.
- A run Semper started that did not complete gets one note at its end, "Run failed: The model provider timed out after 3 retries.", with Hermes's reason from the run's live stream (1.5, 2.3). It closes the run as settled, like a failed turn. When Semper learned the end from a read, the note says Semper does not know why.
- A receipt block (`semper-receipt`) in an agent message is read as for every agent (DESIGN 6).
- Tool calls and tool results become quiet notes ("Used calendar_list", "terminal failed (exit code 1)"), never their output. A blocked approval shows Hermes's own summary ("Blocked: You denied this command..."), so a timeout is visible in the thread too. Each call also carries its **step** (DECISIONS 215): `tool_calls[].function.name`, what it touched from `function.arguments` (the first of `command`, `path`, `url`, `query` and a few more, one line, never a line that looks like a credential), and the call's `id`; a `tool` row is that call's result, by `tool_call_id`, failed when it was blocked, exited with a code other than 0 or carried an error. An assistant row with words keeps its words in the thread; its calls are listed in the run's work line.
- Hermes's run usage is not shown (DECISIONS 217): the session's token and cost counters are the whole session's, `token_count` on a row counts its words, and the run answer's `usage` comes only for a run Semper starts through `/v1/runs` and is not in Hermes's own docs.

Rows Hermes rewrites in place, deactivates (rewind, undo, compaction) or deletes are not mirrored: Semper keeps what it read, and re-reads a row's new content when its session changes (section 4.4).

### 1.3 Sends: Semper's own session, the nonce as the key

API routes cannot write into a session another surface owns: `POST /v1/runs` answers **409 `permission_denied`** for a CLI, TUI or chat session ([gateway/session_api_turn.py#L175-L179](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/session_api_turn.py#L175-L179)). So:

- Semper talks to each profile in **one API session of its own**, `semper-<8 hex>`, made when the profile is connected and kept in `config.toml`. Reconnecting the same profile keeps it. A new session id is accepted and becomes an API-owned session (section 4.5).
- A send is `POST /v1/runs` with `{"input": text, "session_id": <Semper's session>}` and the outbox nonce as its **`Idempotency-Key`**. An identical retry with the same key returns the original run (202, `Idempotency-Replayed: true`) for 24 h, even after a Hermes restart (section 4.5).
- `SendStatus` for a nonce Semper does not know (after a Semper restart, or a send whose answer was lost) says **not found** only when `/v1/capabilities` advertises `runs_idempotency.supported`, so the outbox's resend with the same key is replayed and never runs twice. Without that flag it says unknown and nothing is resent (ARCHITECTURE 10).
- **Which run a send landed in.** Hermes's rows name no run, but only Semper starts turns in its session: the normalizer marks a user row there (`from_semper`), and the reducer joins it to the oldest send to that profile in no run yet with the same words (DECISIONS 184).
- Every other session is read only in Semper: a chat begun in Telegram or the CLI has no box, and says that Hermes takes messages for it only where it started. A scheduled job's chat has none either. What you write on the agent's page goes to Semper's own session.

### 1.4 Asks and approvals

Hermes asks a person two things during a run, as **pending controls** on `GET /v1/runs/{id}` (section 4.6):

| Hermes | Semper ask kind | What Semper offers | Call |
| --- | --- | --- | --- |
| `approval`: run a risky command | `permission` | **Approve once**, Deny | `POST /v1/runs/{id}/approval` with `choice` `once` or `deny` |
| `clarify`: a question, maybe with choices | `choice` | an option, a typed answer, Skip | `POST /v1/runs/{id}/clarify` with `answer` (`""` is skip) |

Rules:

- **No words with an approval** (DECISIONS 167). `POST /v1/runs/{id}/approval` takes only a `choice`, and a message to the agent waits behind the open run, so a Hermes approval has no box to say what to change (`Capabilities.AskReplies` is false). A clarify takes a typed answer already.
- **Approve is `once`, never `session` or `always`.** Those two add to Hermes's allowlist. The adapter has no code path that sends them: it maps Approve to `once` and Deny to `deny`, and refuses any other action.
- An answer quotes the `prompt_id` and `execution_generation` the person saw. Hermes refuses a stale one with 409 (section 4.7).
- **Approvals expire.** Hermes denies an unanswered approval after `approvals.timeout`, 300 s by default in the source, and goes on without an answer to a clarify after `clarify.timeout`, 90 s by default (section 4.9). In canonical mode **neither the timeout nor the deadline reaches API clients**: no route, no capability and no event carries it. So Semper shows a deadline of *the time Semper first saw the prompt plus the timeout*: Hermes's default, or the profile's `approvals.timeout` when the person told Semper (`semper hermes connect --approval-timeout 60s`, kept in `config.toml` as `approval_timeout_s`). A detail line says which. At that time the timer marks the ask **expired**; a read that finds the prompt gone after its deadline also says expired. If `approvals.timeout` was changed and Semper was not told, Semper's deadline is wrong, and a prompt Hermes gave up on before it shows as settled elsewhere (the thread's "Blocked: No answer within ..." note still says what happened). The clarify timeout always uses Hermes's default.
- **Seen live (2026-11-15, Hermes v0.18.0): the approval timed out after 60 s, not 300 s.** The source at the commit above says the default moved from 60 s to 300 s because "60s failed closed before Telegram taps landed", so an older default or a `config.yaml` written by an older Hermes keeps 60 s. Semper keeps 300 s as its default (it follows the source) and cannot read the profile's value: on such an install, run `semper hermes connect --approval-timeout 60s` once, with the same key.
- Only **runs Semper started** can be answered, because nothing lists runs (section 5) and an approval prompt is never stored in the transcript (section 4.10). Asks raised in Telegram or the CLI are answered there; Semper sees their outcome as a tool note.
- How an ask ended: what Semper sent (approved, denied, answered, skipped); else expired when the deadline passed; else `settled` (answered elsewhere, for example by a WebSocket viewer). Hermes itself publishes the same `approval.settled` event for an answer and a timeout (section 4.9).
- Hermes has no app Semper can open, so Hermes asks never show "Open in ...". Hermes's `smart` approvals (a model approves) are not visible to Semper at all: inferred, unverified.

### 1.5 Live status and following a run (DECISIONS 099)

Hermes has no stream of all activity. Per run there is polling (`GET /v1/runs/{id}`) and a live stream (`GET /v1/runs/{id}/events`, section 4.12). Semper polls the **runs it started** each time it reads the roster (every 15 s, 2 s while the agent is on screen): `Running` while one is not over, `AwaitingUser` while a prompt waits, `Activity` from the run's `tool`. Work started elsewhere (Telegram, cron) shows only through new messages. The newest session's id, count and last activity, plus the open prompts, make the change detector (`newestEntryId`).

While a run Semper started is open, Semper also **follows its live stream**:

- An event is never an input by itself. An approval or a question asked or settled tells the poller to read the agent now (`Poller.Wake`), so the ask shows within a moment instead of at the next read, and the read records it as before (2.2). A tool start is the agent's activity.
- The run's end closes the stream and wakes a read. `run.failed`, `run.cancelled` and `run.interrupted` are kept, untouched, for the run's end entry (2.3): `run.failed` is the only place Hermes says why a run failed.
- A dropped connection is opened again with `Last-Event-ID`, so Hermes replays only what came after; three drops in a row without an event, or a 404 (Hermes swept the run's transport, 300 s after the run started when nobody listened), give the stream up. Then Semper reads at once and goes on with reads only: an approval shows at the next read, and a failure says "Semper lost its live view of this run, so it does not know why". Nothing is guessed from a stream that stopped.
- A stream silent for 45 s, not even a keepalive (Hermes writes one every 10 s), counts as a drop.
- Following stops when the run ends, when the provider stops, or when Semper stops. The adapter writes nothing: reads stay the inputs, the reducer stays pure, the one writer records them.

### 1.6 Cron jobs are routines (DECISIONS 101)

A profile's cron jobs (`/api/jobs`, section 4.13) are its agent's routines, in the same Routines section of Details as Claude deployments (DECISIONS 086, 089).

**What Semper shows.** Every job, paused ones included (`include_disabled=true`), except a one-shot that ran its last time (`state: completed`): its name (Hermes names a job without one by its prompt's first 50 characters), what it asks, the schedule (a cron expression in words, with its `timezone` when the job pins one, else Hermes's own words such as "Every 30m"), on or paused (with Hermes's `paused_reason` when it gave one), the next run while on, and its latest attempt (`latest_execution`: started, or failed with Hermes's error; else `last_run_at` and `last_status`). A recurring job Hermes cannot schedule (`state: error`) says so with Hermes's error. On a Hermes on another machine, a cron that pins no zone runs in the server's zone, which the API does not say: Semper shows it as in "Hermes's time zone", and drops a job time that has no offset instead of reading it in this computer's zone (Hermes sends offsets, so this is a guard; DECISIONS 109). Hermes has no app, so there is no "Open in" link. The runs are not linked to their thread run: a job's record does not name its session (the cron session's id, `cron_<job id>_<time>`, is a legacy pattern, inferred, not used).

**Reads.** Jobs are read with the roster at most once a minute, and again right after an action. A failed read keeps the last list and never fails the roster; a Hermes without cron (404 on an older one, 501 without the cron module) has no routines.

**Run now, Pause and Resume.** Each is one click, held for the Undo window, recorded as a `routine` verb and delivered once by the outbox (DECISIONS 089): `POST /api/jobs/{id}/run`, `/pause` or `/resume`, with no body. Semper offers Run now and Pause for a job that is on, and only Resume for a paused one, because Hermes's run also un-pauses a paused job (DECISIONS 061). Pause and Resume show only when the routine-pause setting is on (Settings, Sending), as for every provider. It refuses anything else in words before calling Hermes.

- No call has an idempotency key. An unclear answer (5xx, a timeout, a lost connection) ends as unknown and is never sent again.
- A refusal changed nothing and says why: 404 ("Hermes no longer has this job"), 400 with Hermes's words, 501 (no cron module). A 401 or 403 is the key refused.
- **Live writes are gated as Claude deployment writes are** (CLAUDE_API 1.6): the dev guardrail (DECISIONS 016) applies, so a dev build acts only on agents in `SEMPER_DEV_SEND_BOTS`, and no verb has run against a real Hermes yet. **How to turn it on:** on a dev build, put the Hermes agent's id (`hermes-agent` for the default profile) in `SEMPER_DEV_SEND_BOTS` and start `semper serve`; for Pause and Resume also set Settings, Sending, "Pause and resume routines from Semper" to On. The installed app has no guardrail (DECISIONS 054): there each click is the go. Tested on `hermesmock` only.

### 1.7 What Semper does not do with Hermes yet

- **Stop** (DECISIONS 204): only a run Semper started (1.3), and only when every connected profile's Hermes lists `run_stop` in its capabilities (4.1); Stop then sends `POST /v1/runs/{id}/stop` (4.15) once for each of the agent's runs that still works, read again first. A run started in Telegram, the CLI or a cron job is not Semper's to see, so it is stopped in Hermes. An older Hermes without `run_stop` shows Stop as not offered, with "Update Hermes, or stop it in Hermes". Tested on `hermesmock` only.
- No steer, and no `resolve-unknown` for a run whose owner restarted.
- Semper cannot read Hermes's approval mode (`approvals.mode`: smart by default, manual, off) or its command allowlist: they live in Hermes's config file, and no API route shows them. Settings, Rules says so with a link to Hermes's security docs (DECISIONS 205). A command Hermes's smart mode approved by itself leaves no mark Semper reads, so Semper labels none.
- No job create, edit or delete: only the three verbs in 1.6.
- After a Semper restart, the runs it was tracking are forgotten except those with an open ask (the poller re-reads open asks by entry id, which names the run, and follows that run again). An approval that appears later on a forgotten run is not seen; Hermes denies it after its timeout and the thread shows the blocked note.
- The approval timeout cannot be read from Hermes (1.4): only told, from the CLI. The Settings connect form has no field for it yet.
- No files with a message (DECISIONS 135). A run takes text only (4.5), so a Hermes agent's composer says: "Hermes takes text only through its API, so Semper cannot send it files. Paste the words instead, or send the file in Hermes's own chat." `hermes.Adapter.Send` refuses files too.

## 2. What Semper records

Inputs are the source of truth (DECISIONS 004). The adapter wraps what Hermes returned so the normalizer can work offline, and keeps Hermes's own record untouched inside. Both shapes are Semper's.

### 2.1 A message entry

```json
{"kind":"message","id":"m123","seq":123,"via":"semper",
 "session":{"id":"semper-1a2b3c4d","source":"api_server","title":"..."},
 "message":{ ...one row of GET /api/sessions/{id}/messages, untouched... }}
```

`id` is `m` plus the message id; `seq` is the message id. `via` is `"semper"` only for Semper's own session.

### 2.2 An ask entry

```json
{"kind":"ask","id":"ask:<run_id>:<prompt_id>","run_id":"run_...","session_id":"semper-...",
 "seen_at_ms":1794731405000,"timeout_s":300,"state":"pending",
 "prompt":{ ...one item of pending_controls, untouched... },
 "answer":"Staging"}
```

`state` is `pending`, `approved`, `denied`, `answered`, `skipped`, `expired` or `settled`; `answer` only for `answered`. `seen_at_ms` is when Semper first saw the prompt (Semper's clock, not Hermes's). A new `execution_generation` of the same prompt is a new version of the entry. The entry has no `seq`.

### 2.3 A run's end entry

For a run Semper started that ended `failed`, `cancelled` or `interrupted` (one that completed needs none: its last row says `stop`):

```json
{"kind":"run_end","id":"end:<run_id>","run_id":"run_...","session_id":"semper-...",
 "status":"failed","seen_at_ms":1794731410000,"followed":"live",
 "event":{ ...the run.failed, run.cancelled or run.interrupted frame's data, untouched... }}
```

`event` is there only when Semper read it on the run's stream (`followed: "live"`). Without it, `followed` is `"lost"` when Semper gave the stream up, and absent when Semper was not following. The note is "Run failed: <Hermes's error, first line>", "Run stopped in Hermes.", "Run interrupted: ...", or, without an event, "Run failed. Semper lost its live view of this run, so it does not know why." It is at the event's `timestamp` (Hermes's clock) when there is one, else `seen_at_ms`, and it ends the turn. `failed` and `interrupted` fail the run, with the reason: Hermes writes `interrupted` when its own gateway stops or restarts under a run, so the work was not done (DECISIONS 378). `cancelled` is a person's stop: the run ended, it did not fail.

The normalizer is `internal/provider/hermes/normalize` (version 10: version 3 added turn ends, version 4 adds `via` from each message's session source and the run's end entry, version 8 a failed turn and its reason, version 9 the chat an entry is in, version 10 fails a run Hermes's own shutdown cut off), with fixtures in `testdata/fixtures/hermes` and golden facts in `testdata/golden/hermes-normalize`.

## 3. Connection, auth and network policy

### 3.1 Turning the API server on (Docs)

In the profile's `.env` (`~/.hermes/.env` for the default profile):

```bash
API_SERVER_ENABLED=true
API_SERVER_KEY=<16 or more characters>
```

then `hermes gateway`. It listens on `127.0.0.1:8642` (`API_SERVER_HOST`, `API_SERVER_PORT`). A missing key, a placeholder, or a key under 16 characters **stops the server from starting**, loopback included ([api_server.py#L3880-L3940](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L3880-L3940)).

### 3.2 Auth (Source)

- `Authorization: Bearer <API_SERVER_KEY>`, exactly `Bearer ` and one space, compared in constant time ([api_server.py#L1413-L1433](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L1413-L1433)).
- A refusal is 401 `{"error":{"message":"Invalid gateway API key (API_SERVER_KEY)","type":"gateway_auth_error","code":"gateway_auth_failed"}}`. Semper maps 401 and 403 to "Hermes refused Semper's key".
- `/p/<profile>/...` needs **that profile's** key; unprefixed and `/p/default/` use the default key. A named profile without a usable key refuses everything with 401. An unknown profile is 404 `{"error":"Unknown or unconfigured profile","code":"profile_unknown"}` ([api_server.py#L1389-L1404](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L1389-L1404), [api_server_profile_prefix.py#L58-L83](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_profile_prefix.py#L58-L83)).
- A request with an `Origin` not on `API_SERVER_CORS_ORIGINS` gets a bare 403 before auth. **Semper never sends `Origin`.**
- The server never redirects; Semper refuses a redirect anyway.
- Run idempotency keys are scoped to the profile and the key: rotating `API_SERVER_KEY` orphans old keys ([api_server_runs.py#L419-L427](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L419-L427)).

### 3.3 Semper's policy for the key (DECISIONS 059)

The key gives "full access to hermes-agent's toolset, including terminal commands" (docs), so it is a credential:

- It lives only in the OS keychain (service `semper`, item `hermes-api-key:<agent id>`), is registered for redaction, and never reaches a log, an error, a response or `config.toml`. `config.toml` holds the profile's id, base URL and Semper's session id.
- `semper hermes connect` reads it from standard input, never a flag, so it stays out of shell history. Settings sends it once through `ConnectProvider`, which never returns it.
- `internal/provider/endpoint` allows only the configured endpoint: that scheme, host, port and path prefix, no user info, no query. On this computer (a loopback literal, 127.0.0.0/8 or `::1`, or `localhost`) it is `internal/provider/loopback`, unchanged: http or https, dialed to the loopback address itself (never DNS for `localhost`). Any other host must be https (3.4). Either way it never uses a proxy and hands back a redirect instead of following it.

### 3.4 A Hermes on another machine (DECISIONS 109)

Semper connects to a Hermes on a server over **https only**. Hermes serves plain http on loopback, so put something in front of it that speaks https with a certificate your computer already trusts, and give Semper that address in Settings, Connections, Hermes Agent, or with `semper hermes connect --url https://...`.

How to expose Hermes safely:

- **Keep Hermes on loopback on the server.** Leave `API_SERVER_HOST` at `127.0.0.1` and let only the proxy reach it. Never open port 8642 to the internet: the key gives terminal access (3.3).
- **Tailscale, the simplest.** On the server, `tailscale serve --bg 8642` serves Hermes at the machine's tailnet name, such as `https://vps.tail1234.ts.net`, with a certificate from a public authority, and only devices on your tailnet can reach it (HTTPS certificates must be on for the tailnet; Tailscale's docs give the exact command for your version). Then connect `https://vps.tail1234.ts.net`.
- **A reverse proxy.** Caddy gets a certificate on its own: `hermes.example.com { reverse_proxy 127.0.0.1:8642 }`. With nginx, `proxy_pass http://127.0.0.1:8642;`, plus `proxy_buffering off;` so a run's live stream (4.12) is passed on as it comes, and a `proxy_read_timeout` over 60 s. Add the proxy's own limits (an IP allow list, a VPN) on top of Hermes's key, not instead of it.
- **SSH still works.** Forward the port and connect the local end: `ssh -N -L 8642:127.0.0.1:8642 you@your-vps`, then `http://127.0.0.1:8642`. Nothing on the server listens outside loopback.
- A profile under `/p/<name>` keeps its prefix: `https://vps.tail1234.ts.net/p/alice`.

What Semper checks, before the key leaves this computer:

- The address is `https`, a DNS name or an IP literal (not 0.0.0.0, `::`, multicast or a zone), with exactly the host, port (443 when missing) and path prefix you entered. No user name or password in the address, no query. Plain `http` to another machine is refused: "Use an https address for a Hermes on another machine. Tailscale Serve or a reverse proxy gives you one."
- The certificate is checked against the system's roots and the host's name, with TLS 1.2 or later. There is no option to skip the check, and no private authority yet. A certificate that fails stops the connection at the handshake, so the key is never sent, and Semper says what is wrong: "its certificate is not signed by an authority this computer trusts", "is for another name, not ...", or "has expired or is not valid yet". The Settings row says "Semper stopped reading Hermes: ... The key was not sent. Fix the certificate on the server, then click Retry."
- Only that host and port are dialed, never through `HTTP_PROXY` or `HTTPS_PROXY`, and a redirect is refused (a proxy that redirects to a sign-in page cannot be used).

Timeouts on another machine: 30 s a call (20 s on this computer), 10 s to find the host and connect, 10 s for the TLS handshake, and a TCP keep-alive every 30 s so a connection a sleeping laptop broke is noticed. A run's stream keeps its 45 s silence limit: Hermes writes a keepalive every 10 s. A proxy that holds the stream back looks silent; Semper then opens it again, gives it up after three drops and reads instead (1.5), so asks still show, a little later. Caddy and `tailscale serve` pass an event stream on as it comes (Inferred from how both proxy `text/event-stream`, not tried with a real Hermes).

`semper hermes status` and `semper doctor` say where each profile is ("Reads Hermes at https://...") and whether it answers, with one read (`GET /v1/models`).

## 4. Calls Semper makes

### 4.1 `GET /v1/capabilities` (Source)

On connect and on start. Semper reads `model` and `features.runs_idempotency` = `{"supported": true, "durable": <bool>, "retention_seconds": 86400}` ([api_server.py#L2350-L2376](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L2350-L2376), [api_server_runs.py#L295-L299](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L295-L299)). Other facts: approvals are `features.run_approval_response` (the docs say `run_approval`, which is the endpoint key); `/clarify` is **not advertised** at all; `jobs_admin` is `false` although `/api/jobs` works.

After a failed roster read, Semper asks again. It offers Stop only once Hermes advertises `features.run_stop` again. It retries an uncertain send only once Hermes advertises `features.runs_idempotency.supported` again. If this endpoint is missing, Semper still reads sessions with both actions off.

### 4.2 `GET /v1/models` (Source)

`{"object":"list","data":[{"id":"<model>","object":"model","created":...,"owned_by":"hermes","permission":[],"root":"<model>","parent":null}, ...route aliases]}`. The first item is the profile: `API_SERVER_MODEL_NAME` if set, else the profile name unless it is `default` or `custom`, else `hermes-agent`; under `/p/<name>` the profile name always ([api_server.py#L1312-L1322](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L1312-L1322)). No endpoint returns the profile name as a field. Semper reads it on connect and on every roster read; the item is the agent's raw record.

### 4.3 `GET /api/sessions` (Source)

- Query: `limit` (default 50, max 200), `offset` (max 1,000,000), `source`, `include_children`. Bad numbers fall back to the default.
- Answer: `{"object":"list","data":[session...],"limit","offset","has_more"}`, no total. Sorted by freshest activity, then `started_at`, then `id`, descending. **Pinned sessions are appended to every page**, so Semper de-duplicates by id ([api_server.py#L2517-L2569](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L2517-L2569)).
- Every surface is listed (CLI, local, Telegram and other platforms, cron, API); archived, hidden and sub-agent rows are not.
- A session: `id`, `source`, `user_id`, `model`, `title`, `started_at`, `ended_at`, `end_reason`, `message_count`, token and cost counters, `parent_session_id`, `last_active`, `preview`, `pinned`, `archived`, `hidden`, and a few computed flags ([api_server.py#L2437-L2470](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L2437-L2470)). Times are Unix float seconds. A compressed session is listed under its live tip's id.
- `source` is free text: `cli`, `local`, `telegram`, `discord`, `slack`, `signal`, `email`, `cron`, `api_server`, `bot_room`, and plugin platforms. Semper keeps it raw.
- Semper reads one page (50) per fetch, and pages on during the first 7-day backfill. A session is read only when its `message_count` or `last_active` changed since Semper last read it.

### 4.4 `GET /api/sessions/{id}/messages` (Source)

- Query: `limit` (max 500), `offset`, `order` (`oldest` or `latest`), `include_compacted`. No limit gives the newest 500. A limit without `order` starts at the oldest. `order=latest` with `offset` skips the newest rows. Rows are always oldest first. There is no cursor and no total ([api_server.py#L2727-L2758](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L2727-L2758)). The docs' `inline_images` is not implemented on this route.
- A row: `id`, `session_id`, `role`, `content`, `tool_call_id`, `tool_calls`, `tool_name`, `timestamp`, `token_count`, `finish_reason`, `reasoning`, `reasoning_content`, `display_kind` ([api_server.py#L2472-L2479](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L2472-L2479)).
- `id` is `INTEGER PRIMARY KEY AUTOINCREMENT` on the one `messages` table: **global across a profile's sessions**, not across profiles ([hermes_state_common.py#L538-L569](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/hermes_state_common.py#L538-L569)). `timestamp` is Unix float seconds. Rows are ordered by id, never by time.
- `role`: `user`, `assistant`, `tool`, `system`, and in old stores `session_meta`. `content` is a string, `null`, or a list of parts. `tool_calls` is the OpenAI shape with `arguments` as a JSON string. `display_kind`: `null`, `hidden`, `failed_turn`, `content_refused`, `steer`, `internal_notification`, `process_complete`, `async_delegation_complete`, and more.
- **Rows change after they are written**: a user row is rewritten after the turn prologue, a failed turn's row is replaced, `display_kind` is set later, repair edits content, and rewind, undo or compaction deactivate rows ([hermes_state_messages.py#L1044-L1071](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/hermes_state_messages.py#L1044-L1071)). Semper remembers the content of what it returned and returns a row again when its content changed and its session was read; deactivated rows stay in Semper.
- **Seen live (2026-11-15, Hermes v0.18.0):** the prompt of a run started with `POST /v1/runs` is stored as a `user` row with `display_kind: internal_notification`, the kind Hermes also uses for self-injected background notices. In Semper's own session every user row is a prompt Semper sent, so Semper reads it as the person's message there whatever its display kind (normalizer version 2). A turn that fails is answered by an `assistant` row with `display_kind: failed_turn` ("Your request was not processed..."), and the session ends with a `session_meta` row.
- Semper reads `order=latest` pages of the fetch's page size until it reaches its cursor, the start of the session, the backfill limit, or the walk limit (then it reports a gap).

### 4.5 `POST /v1/runs` (Source)

- Body: `input` (a string), `session_id`, and optionally `instructions`, `conversation_history`, `previous_response_id`, `model`, `provider`, `model_options`. Semper sends only `input` and `session_id`.
- `input` is the message: a string, or a list whose last item's `content` is used (`_run_user_message` in `api_server_runs.py`); earlier items become history with only their text parts kept. Nothing in the API server reads an image, a file or a data URL from it, so a run takes text only (read 2026-11-16 for DECISIONS 135).
- `session_id`: any non-empty string without `..`, `/` or `\`; a new one becomes an API-owned session; a deleted one is 409 `not_found`; another surface's is 409 `permission_denied` ([gateway/session_api.py#L162-L206](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/session_api.py#L162-L206)).
- Answer: **202** `{"run_id":"run_<32 hex>","status":"started","replayed":false}`, with no session id ([api_server_runs.py#L549-L555](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L549-L555)).
- `Idempotency-Key`: 1 to 255 visible ASCII characters (else 400 `invalid_idempotency_key`). The fingerprint is a hash of the parsed body. An exact retry is 202 with `Idempotency-Replayed: true`, the original `run_id`, `"replayed": true` and the current status; the same key with another body is 409 `idempotency_key_conflict`. The ledger keeps keys 24 h, in `runs_idempotency.db`, and is checked before the run cap ([api_server_runs.py#L558-L567](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L558-L567), [api_server_run_idempotency.py#L55-L77](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_run_idempotency.py#L55-L77)). Semper's nonce is a UUID.
- A run that was not admitted keeps no reservation, so a retry after 429 or 503 is safe (docs). 503 `admission_queued` means the input is saved and will run once: Semper counts it as accepted and never resends.

### 4.6 `GET /v1/runs/{id}` (Source)

Canonical answer ([api_server_authority_runs.py#L68-L98](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_authority_runs.py#L68-L98)):

```json
{"object":"hermes.run","run_id":"run_...","status":"running","session_id":"semper-...",
 "admission_id":"<uuid4 hex>","execution_generation":3,"pending_controls":[...],
 "output":"","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0},
 "progress_at":1794731405.2,"tool":"terminal"}
```

- `status`: `queued`, `running`, `waiting_for_approval` (an approval only; a pending clarify stays `running`), `unknown` (not terminal), `completed`, `failed`, `cancelled`. A failed run has **no error text** here. A run of another key or profile is 404 `run_not_found`.
- An approval control: `{"kind":"approval","prompt_id":"<32 hex>","execution_generation":3,"command":"...","description":"...","choices":["once","deny","session","always"]}`, plus `edit` (then choices are only `once` and `deny`) and `timeout_s` only for local-viewer turns, never for API runs ([gateway/session_pending_controls.py#L18-L51](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/session_pending_controls.py#L18-L51)). `command` and `description` are redacted by Hermes.
- A clarify control: `{"kind":"clarify","prompt_id":"<10 hex>","execution_generation":3,"question":"...","choices":[...],"multi_select":false}`.
- No `created_at` or `expires_at` on a control.

### 4.7 `POST /v1/runs/{id}/approval` (Source)

- Body: **exactly** `{"request_id":"<prompt_id>","execution_generation":<int>,"choice":"once"}`. Extra or missing keys are 400 `invalid_params`; `choice` must be one of that prompt's `choices`; no aliases (`approve` is refused) and no bulk answers ([api_server_authority_runs.py#L114-L136](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_authority_runs.py#L114-L136)).
- Answer: 200 `{"run_id":"...","status":"resolved"|"already_resolved","prompt_id":"..."}`. Semper treats `already_resolved` as refused ("already answered").
- Errors (`message` equals `code`): 409 `stale_generation`, 409 `approval_not_pending`, 409 `not_found`, 404 `run_not_found`, 503 `runtime_draining` or `storage_unavailable` with `Retry-After: 1`. Semper shows a 4xx as refused (nothing changed) and never retries an unclear answer.

### 4.8 `POST /v1/runs/{id}/clarify` (Source)

Body exactly `{"request_id":"<prompt_id>","execution_generation":<int>,"answer":"<string>"}`; an empty or blank answer is a skip. Same answer and errors as 4.7; a clarify that is not pending is also `approval_not_pending`. Legacy mode always answers 409 `not_found` ([api_server_runs.py#L1425-L1433](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L1425-L1433)). A multi-select answer is one string (a JSON array); Semper offers only a typed answer there.

### 4.9 Timeouts (Source)

- `approvals.timeout` in `config.yaml`, default 300 s. An unanswered approval **fails closed** (denied, "Silence is not consent") ([tools/approval_context.py#L296-L345](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/tools/approval_context.py#L296-L345), [tools/approval.py#L1132-L1135](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/tools/approval.py#L1132-L1135)).
- `clarify.timeout` (or `agent.clarify_timeout`), default 90 s; `0` or less means no limit ([tools/clarify_gateway.py#L299-L319](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/tools/clarify_gateway.py#L299-L319)).
- In canonical mode **neither reaches an API client**: not in `pending_controls`, not in run status, not in SSE ([gateway/run_turn_runner.py#L769-L777](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/run_turn_runner.py#L769-L777)). After a timeout the prompt leaves `pending_controls`, the status goes back to `running`, and the event is `approval.settled`, the same as for an answer. Semper's handling is in 1.4.

### 4.10 What a settled prompt leaves (Source)

Approval prompts are not persisted. The transcript keeps the assistant's tool call (with the command) and the tool result. A blocked terminal command's result is JSON with `"status":"blocked"`, an `error` starting with `BLOCKED: Command denied by user.` or `BLOCKED: Command timed out without user response.`, and a short `user_summary` for people ([tools/terminal_tool.py#L1136-L1213](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/tools/terminal_tool.py#L1136-L1213), [tools/approval.py#L937-L962](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/tools/approval.py#L937-L962)). An approved command's result carries `"approval": "Command required approval (...) and was approved by the user."`. A clarify result is `{"responses":[{"question","choices_offered","status":"answered|skipped|unanswered","user_response"}],"outcome"}`. Semper turns these into notes. If a turn is lost while parked on a prompt, repair can prune that trace.

### 4.11 Errors and busy answers (Source)

- The usual body: `{"error":{"message","type","param","code"}}`; 401 has no `param`; the jobs API uses `{"error":"<string>"}`; unknown routes are plain text.
- 429 `rate_limit_exceeded` "Too many concurrent runs (max N)" with `Retry-After: 1`, at `gateway.api_server.max_concurrent_runs` (default 10, 0 means none), shared by every run-starting route.
- 503 `runtime_draining`, `storage_unavailable`, `chain_moved`, `gateway_draining` (retry), `admission_queued` (saved, do not resend), `session_db_unavailable`.
- Semper maps 401 and 403 to the key refused (the provider shows "Key refused" and Connect again), 429 to rate limited, 5xx and network errors to unavailable (the poller backs off and shows degraded after 3 failures).

### 4.12 `GET /v1/runs/{id}/events` (Source)

The run's live stream, while it is open (1.5). Semper sends the key, `Accept: text/event-stream`, and `Last-Event-ID` when it opens the stream again ([api_server_runs.py#L1256-L1345](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L1256-L1345)).

- Frames are `id: <seq>` and `data: <json>` with the name in the JSON `event` key, no `event:` line. Comments: `: open` first, `: keepalive` every 10 s, `: stream closed` once the run ended. Every event carries `event`, `run_id`, `timestamp` (Unix float seconds, Hermes's clock) and `seq`.
- Canonical events: `message.delta`, `tool.started` (`tool`, `preview`, `tool_call_id`), `tool.completed` (`tool`, `duration`, `error`, a short redacted `preview`), `approval.request` and `clarify.request` (the same prompt as `pending_controls`), `approval.settled` and `clarify.settled` (only `prompt_id` and `execution_generation`: an answer and a timeout look the same), `run.completed`, `run.failed` (`error`, redacted by Hermes: the only place a failure's text appears; `turn_exit_reason` when the turn ran out), `run.cancelled`, `run.interrupted` ("Gateway shutdown interrupted the run."), `run.queued`, `replay.truncated` (`oldest_retained_seq`: events were lost). The docs' `message.interim`, `reasoning.available` and `subagent.*` exist only in legacy mode ([api_server_runs.py#L1110-L1168](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server_runs.py#L1110-L1168)).
- Hermes keeps the last 1000 events per run for replay. A slow reader is cut off without `: stream closed`. A run's transport is swept 300 s after it started when nobody listens: then the route answers 404 `run_not_found`. A run of another key is 404 too.
- Semper reads it with no overall timeout but gives up after 45 s of silence, and never follows a redirect.

### 4.13 `/api/jobs` (Source)

Cron jobs ([api_server.py#L3276-L3428](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/gateway/platforms/api_server.py#L3276-L3428), [cron/jobs.py](https://github.com/NousResearch/hermes-agent/blob/fd8a6c41ace59b476193c61002ce6a86d667b18a/cron/jobs.py)). Every route needs the key; `/v1/capabilities` says `jobs_admin: false` although they work.

- `GET /api/jobs?include_disabled=true`: `{"jobs":[job...]}`. Without the flag, jobs with `enabled: false` (paused) are left out. A job: `id` (12 hex), `name`, `prompt`, `schedule` (`{"kind":"cron","expr","display"}`, `{"kind":"interval","minutes","display"}` or `{"kind":"once","run_at","display"}`), `schedule_display`, `enabled`, `state` (`scheduled`, `paused`, `running`, or terminal `completed` and `error`), `paused_at`, `paused_reason`, `next_run_at`, `last_run_at`, `last_status` (`ok`, `error`, `delivery_failed`), `last_error`, `timezone` (only when the job pins one; else the profile's zone), `deliver`, `repeat`, and `latest_execution` and `live_execution` (an attempt: `id`, `status` `claimed|running|completed|failed|cancelled|missed|unknown`, `claimed_at`, `started_at`, `finished_at`, `error`). Times are Python `isoformat()` with an offset.
- `POST /api/jobs/{id}/pause`, `/resume`, `/run`: `{"job": ...}`. Pause sets `enabled: false`; resume sets it back and recomputes the next run (a slot missed while paused stays due); run sets `next_run_at` to now, un-pauses the job, and lets the scheduler fire it on its next tick. Run on a finished one-shot is a 500. An id that is not 12 hex is 400 `{"error":"Invalid job ID format"}`; an unknown one is 404 `{"error":"Job not found"}`; without the cron module, 501.
- A job's run is a session whose `source` is `cron`, titled `<job> · Dec 24 07:33`. Its first `user` row is the job's prompt, and the `assistant` row that ends it is the answer: `[SILENT]` when there is nothing to deliver, `[CRON_FAILURE]` and a reason when the job says it failed, and `display_kind: failed_turn` when Hermes could not run it (the reason is then in the job's `last_error`) (DECISIONS 322).

### 4.15 `POST /v1/runs/{id}/stop` (Source, docs)

Advertised in `/v1/capabilities` as `features.run_stop: true`, with the endpoint `("run_stop", ("POST", "/v1/runs/{run_id}/stop"))`; the docs' example shows it too. No body; the same bearer key as every route. Answer: 200 `{"run_id":"...","status":"stopping"}` at once (the docs: "returns immediately"), and the run settles as `cancelled`, with `run.cancelled` on its stream (1.5, 2.3: "Run stopped in Hermes."). A run that already ended answers 200 with its own status. Errors: 404 `run_not_found` (Semper says Hermes no longer has the run), 409 `run_not_active` (nothing to stop, skipped). There is no idempotency key, so an unclear answer is unknown, never sent again, and no further run is asked in that click.

### 4.14 `GET /health` (Source)

`{"status":"ok","platform":"hermes-agent","version":...}`. Semper asks it about once a minute, on the first profile's address, for the version it shows in Settings and in Updates (DECISIONS 149). It sends the profile's key like every other call, to the same address. A Hermes that does not answer it there, or gives no version, leaves the version unknown; nothing else depends on it.

## 5. Calls Semper does not make (yet)

- `POST /v1/runs/{id}/steer`, `/resolve-unknown`. (Stop is made since DECISIONS 204: 4.15.)
- `POST /api/jobs`, `PATCH` and `DELETE /api/jobs/{id}`: Semper does not make, change or delete jobs.
- `GET /health/detailed` (auth, always 200, `readiness` and `api_server.active_runs`). Semper uses the authenticated calls above instead, so a wrong key shows at once. `GET /health` it reads only for the version (4.14).
- Chat Completions, Responses, `POST /api/sessions`, fork, delete, session chat.
- Listing profiles: only the separate dashboard server (`hermes dashboard`, port 9119) has `GET /api/profiles`, with its own auth.

## 6. Verified and inferred, in one place

Verified in the source: everything in sections 3.1, 3.2 and 4 to 5, with the links given.

Inferred by Semper, not stated by Hermes:

- The deadline Semper shows (first seen plus the default or the timeout the person gave) and "expired" for a prompt gone after it.
- `settled` meaning "answered somewhere Semper cannot see".
- That one profile per agent and one thread per profile is the right shape for Semper's users (DECISIONS 058 says what would change it).
- That a run's stream that ends without `: stream closed` dropped, and that three drops in a row mean Semper should read instead.

Unverified, for a real install to check:

- That a real gateway's run stream looks exactly like `hermesmock`'s (the mock follows the source, not a recording). Seen live: a full approval round trip by reads.
- The jobs routes on a real install, and what the first Run now, Pause and Resume do there (1.6).
- How long `GET /v1/runs/{id}` keeps answering after a run ends (the canonical projection reads `state.db`, so it should outlive the 1 h in-memory record).
- What `smart` approvals look like to an API client.
- Whether Nous's hosted Hermes exposes this API.
- A real Hermes on another machine behind `tailscale serve`, Caddy or nginx: Semper is tested against `hermesmock` over https with a test authority only (3.4).

## 7. Questions answered (DECISIONS 061)

1. **The approval timeout.** Hermes's default stays the default, labeled as such. If you changed `approvals.timeout`, tell Semper with `semper hermes connect --approval-timeout 10m` (1 s to 24 h); the ask's deadline and its detail line use it. No route sends it, so the CLI flag is how Semper reads it. Seen live: 60 s on a Hermes v0.18.0 (1.4).
2. **SSE while a run is open.** Built (DECISIONS 099, 1.5): the live test showed a 60 s approval window, which a read every 2 to 15 s can miss most of, and only the stream says why a run failed. Reads stay the inputs.
3. **Labels for other surfaces.** Built (DECISIONS 100): `Message.via` and a quiet "via Telegram" on the message.
4. **A Hermes on another machine.** Connected over https since DECISIONS 109 (section 3.4), with the certificate checked against the system's roots and no way to skip it. Plain http stays for this computer only; an SSH port forward still works.
5. **Jobs as routines.** Built (DECISIONS 101, 1.6): read with the roster, Run now only for enabled jobs (because `POST /api/jobs/{id}/run` also un-pauses a paused one), Pause and Resume behind the routine-pause setting; one click each, with Undo. Tested on `hermesmock` only.
6. **Starting with nothing connected.** `semper serve` now starts with no provider and says how to connect one, so Hermes can be connected from Settings on a fresh install.
