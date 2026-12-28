-- Orus schema v1.
-- All times are INTEGER unix milliseconds (UTC).
-- Three kinds of tables:
--   1. Source of truth: inputs, raw_entries. Never deleted by replay.
--   2. Operational state: cursors, outbox, sessions. Never rebuilt by replay. Replay never delivers anything.
--   3. Derived: events and projections. Dropped and rebuilt by `orus replay`.

CREATE TABLE IF NOT EXISTS schema_migrations (
  version     INTEGER PRIMARY KEY,
  applied_at  INTEGER NOT NULL
);

CREATE TABLE meta (
  key    TEXT PRIMARY KEY,
  value  TEXT NOT NULL
);
-- keys: normalize_version, events_epoch_start_seq, receipt_skill_sha256

------------------------------------------------------------------------------
-- 1. Source of truth
------------------------------------------------------------------------------

CREATE TABLE inputs (
  seq       INTEGER PRIMARY KEY AUTOINCREMENT,
  at        INTEGER NOT NULL,
  kind      TEXT    NOT NULL CHECK (kind IN ('raw', 'roster', 'command', 'clock', 'provider', 'outbox')),
  provider  TEXT,
  bot_id    TEXT,
  payload   BLOB    NOT NULL -- JSON. For 'raw': {"entry_id","content_hash"} pointing at raw_entries
);
CREATE INDEX inputs_by_bot ON inputs (provider, bot_id, seq);

-- Every distinct version of every provider entry we have seen.
-- Entries without a provider id use entry_id = 'noid:' || content_hash.
CREATE TABLE raw_entries (
  provider       TEXT    NOT NULL,
  bot_id         TEXT    NOT NULL,
  entry_id       TEXT    NOT NULL,
  content_hash   TEXT    NOT NULL, -- sha256 hex of the canonical JSON
  provider_seq   INTEGER,          -- if the provider exposes one
  json           BLOB    NOT NULL,
  first_seen_at  INTEGER NOT NULL,
  input_seq      INTEGER NOT NULL REFERENCES inputs (seq),
  PRIMARY KEY (provider, bot_id, entry_id, content_hash)
);
CREATE INDEX raw_entries_by_input ON raw_entries (input_seq);

------------------------------------------------------------------------------
-- 2. Operational state (not derived, not touched by replay)
------------------------------------------------------------------------------

CREATE TABLE cursors (
  provider       TEXT    NOT NULL,
  bot_id         TEXT    NOT NULL,
  last_entry_id  TEXT,
  last_seq       INTEGER,
  tier           TEXT    NOT NULL DEFAULT 'cold' CHECK (tier IN ('hot', 'warm', 'duty', 'cold')),
  next_poll_at   INTEGER NOT NULL DEFAULT 0,
  fail_count     INTEGER NOT NULL DEFAULT 0,
  last_error     TEXT,
  last_ok_at     INTEGER,
  PRIMARY KEY (provider, bot_id)
);

-- Written in the same transaction as the command input that asks for delivery.
CREATE TABLE outbox (
  nonce              TEXT    PRIMARY KEY, -- UUID; for sends it is the provider clientNonce
  command_input_seq  INTEGER NOT NULL REFERENCES inputs (seq),
  client_request_id  TEXT    UNIQUE,      -- from the UI, for idempotent retries
  provider           TEXT    NOT NULL,
  bot_id             TEXT    NOT NULL,
  kind               TEXT    NOT NULL CHECK (kind IN ('send', 'resolve_approval', 'import_skill')),
  body               BLOB    NOT NULL,    -- JSON
  state              TEXT    NOT NULL CHECK (state IN ('queued', 'delivering', 'checking', 'done', 'failed')),
  attempts           INTEGER NOT NULL DEFAULT 0,
  last_error         TEXT,
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);
CREATE INDEX outbox_pending ON outbox (state, updated_at);

CREATE TABLE sessions (
  id_hash     TEXT    PRIMARY KEY, -- sha256 of the cookie value
  created_at  INTEGER NOT NULL,
  expires_at  INTEGER NOT NULL,
  user_agent  TEXT
);

------------------------------------------------------------------------------
-- 3. Derived: events and projections
------------------------------------------------------------------------------

CREATE TABLE events (
  seq           INTEGER PRIMARY KEY AUTOINCREMENT, -- keeps growing across replays
  input_seq     INTEGER NOT NULL,
  at            INTEGER NOT NULL,
  type          TEXT    NOT NULL,
  provider      TEXT,
  bot_id        TEXT,
  run_id        TEXT,
  interrupt_id  TEXT,
  duty_id       TEXT,
  payload       BLOB    NOT NULL -- JSON
);
CREATE INDEX events_by_input ON events (input_seq);

CREATE TABLE bots (
  provider          TEXT    NOT NULL,
  bot_id            TEXT    NOT NULL,
  name              TEXT    NOT NULL DEFAULT '',
  title             TEXT    NOT NULL DEFAULT '',
  description       TEXT    NOT NULL DEFAULT '',
  avatar_shape      TEXT    NOT NULL DEFAULT '',
  avatar_color      TEXT    NOT NULL DEFAULT '',
  is_group          INTEGER NOT NULL DEFAULT 0,
  member_ids        TEXT    NOT NULL DEFAULT '[]', -- JSON array of provider bot ids
  hidden            INTEGER NOT NULL DEFAULT 0,
  gone              INTEGER NOT NULL DEFAULT 0,
  health            TEXT    NOT NULL DEFAULT 'idle' CHECK (health IN ('idle', 'working', 'needs_you', 'missed', 'degraded')),
  last_activity_at  INTEGER,
  open_run_id       TEXT,
  raw               BLOB, -- last roster record, for M0 discovery
  PRIMARY KEY (provider, bot_id)
);

CREATE TABLE messages (
  provider      TEXT    NOT NULL,
  bot_id        TEXT    NOT NULL,
  entry_id      TEXT    NOT NULL,
  run_id        TEXT,
  role          TEXT    NOT NULL CHECK (role IN ('user', 'bot', 'system', 'approval', 'other')),
  text          TEXT    NOT NULL DEFAULT '',
  at            INTEGER NOT NULL,
  at_source     TEXT    NOT NULL CHECK (at_source IN ('entry', 'seen')),
  thread_id     TEXT,
  reply_to_id   TEXT,
  approval      BLOB, -- JSON ApprovalCard when role = 'approval'
  input_seq     INTEGER NOT NULL,
  PRIMARY KEY (provider, bot_id, entry_id)
);
CREATE INDEX messages_by_run ON messages (run_id, at);
CREATE INDEX messages_by_bot_time ON messages (provider, bot_id, at);

CREATE TABLE runs (
  id                TEXT    PRIMARY KEY,
  provider          TEXT    NOT NULL,
  bot_id            TEXT    NOT NULL,
  state             TEXT    NOT NULL CHECK (state IN ('sending', 'running', 'waiting_human', 'succeeded', 'failed', 'settled')),
  source            TEXT    NOT NULL DEFAULT 'inferred' CHECK (source IN ('inferred', 'receipt')),
  trigger           TEXT    NOT NULL DEFAULT 'unknown' CHECK (trigger IN ('unknown', 'user', 'schedule', 'event', 'bot', 'orus')),
  partial           INTEGER NOT NULL DEFAULT 0,
  summary           TEXT    NOT NULL DEFAULT '',
  duty_id           TEXT,
  receipt           BLOB, -- JSON
  receipt_error     TEXT,
  opened_at         INTEGER NOT NULL,
  last_activity_at  INTEGER NOT NULL,
  closed_at         INTEGER,
  first_entry_id    TEXT    NOT NULL,
  last_entry_id     TEXT    NOT NULL,
  message_count     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX runs_by_bot ON runs (provider, bot_id, opened_at DESC);
CREATE INDEX runs_open ON runs (state) WHERE closed_at IS NULL;
CREATE INDEX runs_closed ON runs (closed_at DESC) WHERE closed_at IS NOT NULL;

CREATE TABLE artifacts (
  id      TEXT    PRIMARY KEY,
  run_id  TEXT    NOT NULL,
  kind    TEXT    NOT NULL,
  url     TEXT    NOT NULL,
  title   TEXT    NOT NULL DEFAULT '',
  at      INTEGER NOT NULL
);
CREATE INDEX artifacts_by_run ON artifacts (run_id);

CREATE TABLE interrupts (
  id                   TEXT    PRIMARY KEY,
  kind                 TEXT    NOT NULL CHECK (kind IN ('approval', 'missed_duty', 'question', 'failed_run', 'provider_down')),
  state                TEXT    NOT NULL CHECK (state IN ('open', 'snoozed', 'resolving', 'resolved', 'dismissed', 'expired')),
  provider             TEXT,
  bot_id               TEXT,
  run_id               TEXT,
  duty_id              TEXT,
  title                TEXT    NOT NULL,
  details              BLOB    NOT NULL DEFAULT '[]', -- JSON [{key, value}]
  resolvable           INTEGER NOT NULL DEFAULT 0,
  created_at           INTEGER NOT NULL,
  deadline_at          INTEGER,
  snoozed_until        INTEGER,
  resolved_at          INTEGER,
  resolution           TEXT,
  error                TEXT,
  approval_entry_id    TEXT,
  approval_request_id  TEXT,
  approval_kind        TEXT,
  duty_due_at          INTEGER -- missed_duty only: the window's due time
);
CREATE INDEX interrupts_active ON interrupts (state, deadline_at) WHERE state IN ('open', 'snoozed', 'resolving');
CREATE INDEX interrupts_by_bot ON interrupts (provider, bot_id, state);

CREATE TABLE duties (
  id           TEXT    PRIMARY KEY,
  provider     TEXT    NOT NULL,
  bot_id       TEXT    NOT NULL,
  name         TEXT    NOT NULL,
  schedule     TEXT    NOT NULL,
  time_zone    TEXT    NOT NULL,
  grace_ms     INTEGER NOT NULL DEFAULT 900000,     -- 15 min
  lookback_ms  INTEGER NOT NULL DEFAULT 43200000,   -- 12 h
  expect       TEXT    NOT NULL DEFAULT 'receipt_ok' CHECK (expect IN ('receipt_ok', 'any_activity')),
  paused       INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL
);

CREATE TABLE duty_windows (
  duty_id     TEXT    NOT NULL,
  due_at      INTEGER NOT NULL,
  state       TEXT    NOT NULL CHECK (state IN ('pending', 'met', 'missed', 'waived')),
  run_id      TEXT,
  decided_at  INTEGER,
  PRIMARY KEY (duty_id, due_at)
);

CREATE TABLE provider_state (
  provider    TEXT    PRIMARY KEY,
  health      TEXT    NOT NULL DEFAULT 'disconnected' CHECK (health IN ('ok', 'degraded', 'auth_expired', 'disconnected')),
  reason      TEXT,
  since       INTEGER,
  last_ok_at  INTEGER
);
