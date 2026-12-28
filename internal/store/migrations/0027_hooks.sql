-- Hooks, phase 1 (DECISIONS 218 to 221): an email
-- in a watched mailbox, or a signed webhook delivery, handed to one agent
-- through the normal send path.
--
-- hooks and hook_events are projections of their inputs: replay rebuilds
-- them. hook_cursors is operational, like cursors: replay never touches it.

-- One row per hook, removed ones too, so an old run still names its hook.
CREATE TABLE hooks (
  id                  TEXT    PRIMARY KEY, -- id("hook", the command id of the first save)
  name                TEXT    NOT NULL,
  kind                TEXT    NOT NULL CHECK (kind IN ('email', 'webhook')),
  source_id           TEXT    NOT NULL DEFAULT '', -- the mailbox; empty for a webhook
  rule                TEXT    NOT NULL,            -- JSON: from, words, except, folder, any_thread
  provider            TEXT    NOT NULL,            -- the one agent it sends to
  bot_id              TEXT    NOT NULL,
  note                TEXT    NOT NULL DEFAULT '', -- what the person wants the agent to do
  include             TEXT    NOT NULL CHECK (include IN ('first_lines', 'whole', 'who_and_what')),
  limits              TEXT    NOT NULL,            -- JSON: per_hour, per_day, per_sender_hour
  position            INTEGER NOT NULL,            -- first match wins, in this order
  state               TEXT    NOT NULL CHECK (state IN ('off', 'on', 'paused')),
  paused_reason       TEXT,                        -- person, all, burst, failures
  confirmations_left  INTEGER NOT NULL DEFAULT 3,
  failures            INTEGER NOT NULL DEFAULT 0,  -- failed sends in a row
  consent_seq         INTEGER,                     -- the input that last turned it on
  version             TEXT    NOT NULL,            -- content hash, checked on edits
  created_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL,
  last_fired_at       INTEGER,
  removed             INTEGER NOT NULL DEFAULT 0
);

-- One row per event a hook's rule matched, and what Semper decided.
CREATE TABLE hook_events (
  event_id      TEXT    PRIMARY KEY, -- id("hev", source id, event key)
  hook_id       TEXT    NOT NULL,    -- the hook that won the match
  hook_version  TEXT    NOT NULL,
  kind          TEXT    NOT NULL,
  source_id     TEXT    NOT NULL,
  from_address  TEXT    NOT NULL DEFAULT '',
  subject       TEXT    NOT NULL DEFAULT '',
  received_at   INTEGER,
  seen_at       INTEGER NOT NULL,    -- the input's time
  decision      TEXT    NOT NULL CHECK (decision IN ('fire', 'confirm', 'held', 'skipped')),
  reason        TEXT,
  also_matched  TEXT    NOT NULL DEFAULT '[]', -- JSON hook ids
  event         BLOB    NOT NULL,    -- JSON: the event as recorded (sanitized, never a body over 4,000 characters)
  fire_nonce    TEXT,                -- the send, once sent by the hook or the person
  fired_by      TEXT,                -- hook | person
  fired_at      INTEGER,
  failed        TEXT,                -- why the send failed, when it did
  dropped_at    INTEGER,
  input_seq     INTEGER NOT NULL
);
CREATE INDEX hook_events_by_hook ON hook_events (hook_id, seen_at);
CREATE INDEX hook_events_by_time ON hook_events (seen_at);

-- Where each watched folder was read up to: UIDVALIDITY and the last UID.
CREATE TABLE hook_cursors (
  source_id    TEXT    NOT NULL,
  folder       TEXT    NOT NULL,
  uidvalidity  INTEGER NOT NULL,
  last_uid     INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  PRIMARY KEY (source_id, folder)
);

-- A send a hook made, the run it opened and the message it shows as.
ALTER TABLE sends ADD COLUMN hook_id TEXT;
ALTER TABLE sends ADD COLUMN hook_event_id TEXT;
ALTER TABLE runs ADD COLUMN hook_id TEXT;
ALTER TABLE messages ADD COLUMN hook_id TEXT;

-- interrupts gains the kind 'hook' and a column naming its hook. SQLite
-- cannot change a CHECK in place, so the table is copied, with its indexes.
-- Nothing references it. A projection: replay rebuilds it.
CREATE TABLE interrupts_v27 (
  id                   TEXT    PRIMARY KEY,
  kind                 TEXT    NOT NULL CHECK (kind IN ('approval', 'missed_duty', 'question', 'failed_run', 'provider_down', 'hook')),
  state                TEXT    NOT NULL CHECK (state IN ('open', 'snoozed', 'resolving', 'resolved', 'dismissed', 'expired')),
  provider             TEXT,
  bot_id               TEXT,
  run_id               TEXT,
  duty_id              TEXT,
  title                TEXT    NOT NULL,
  details              BLOB    NOT NULL DEFAULT '[]',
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
  duty_due_at          INTEGER,
  hook                 TEXT -- hook only, JSON: face, hook_id, event_ids, mailbox_id
);
INSERT INTO interrupts_v27 (id, kind, state, provider, bot_id, run_id, duty_id, title, details, resolvable, created_at, deadline_at,
  snoozed_until, resolved_at, resolution, error, approval_entry_id, approval_request_id, approval_kind, duty_due_at)
  SELECT id, kind, state, provider, bot_id, run_id, duty_id, title, details, resolvable, created_at, deadline_at,
  snoozed_until, resolved_at, resolution, error, approval_entry_id, approval_request_id, approval_kind, duty_due_at FROM interrupts;
DROP TABLE interrupts;
ALTER TABLE interrupts_v27 RENAME TO interrupts;
CREATE INDEX interrupts_active ON interrupts (state, deadline_at) WHERE state IN ('open', 'snoozed', 'resolving');
CREATE INDEX interrupts_by_bot ON interrupts (provider, bot_id, state);
