-- The verbs that act on an agent beyond sending and answering (DECISIONS 077 to 079).
--
-- 1. A run's rating, from a `rate` command input: good, not_good, or NULL when
--    not rated. A projection column: replay rebuilds it from the inputs.
ALTER TABLE runs ADD COLUMN rating TEXT CHECK (rating IS NULL OR rating IN ('good', 'not_good'));

-- 2. The outbox takes a new kind, `action`: Stop and the routine
--    verbs. SQLite cannot change a CHECK in place, so the table is
--    copied into one that allows it. Nothing references the outbox.
CREATE TABLE outbox_v5 (
  nonce              TEXT    PRIMARY KEY, -- UUID; for sends it is the provider clientNonce
  command_input_seq  INTEGER NOT NULL REFERENCES inputs (seq),
  client_request_id  TEXT    UNIQUE,      -- from the UI, for idempotent retries
  provider           TEXT    NOT NULL,
  bot_id             TEXT    NOT NULL,
  kind               TEXT    NOT NULL CHECK (kind IN ('send', 'resolve_approval', 'import_skill', 'action')),
  body               BLOB    NOT NULL,    -- JSON
  state              TEXT    NOT NULL CHECK (state IN ('queued', 'delivering', 'checking', 'done', 'failed')),
  attempts           INTEGER NOT NULL DEFAULT 0,
  last_error         TEXT,
  created_at         INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL,
  result             TEXT CHECK (result IS NULL OR result IN ('accepted', 'rejected', 'unknown'))
);
INSERT INTO outbox_v5 (nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, last_error, created_at, updated_at, result)
  SELECT nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, last_error, created_at, updated_at, result FROM outbox;
DROP TABLE outbox;
ALTER TABLE outbox_v5 RENAME TO outbox;
CREATE INDEX outbox_pending ON outbox (state, updated_at);
