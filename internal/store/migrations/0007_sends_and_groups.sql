-- Every send Semper recorded, as a projection of the send commands, the
-- outcome of their delivery and the entries that show them (DECISIONS 034):
-- the run each send landed in, and the batch and saved group it went with.
-- Derived: dropped and rebuilt by `semper replay`.
CREATE TABLE sends (
  nonce              TEXT    PRIMARY KEY, -- the outbox nonce, the provider's clientNonce
  client_request_id  TEXT,
  provider           TEXT    NOT NULL,
  bot_id             TEXT    NOT NULL,
  state              TEXT    NOT NULL CHECK (state IN ('queued', 'accepted', 'rejected', 'unknown')),
  error              TEXT,
  run_id             TEXT,                -- once an entry with the nonce is seen
  batch_id           TEXT,                -- sends made together share it
  group_id           TEXT,                -- a send to a saved group
  text               TEXT    NOT NULL DEFAULT '',
  at                 INTEGER NOT NULL     -- when it was asked for
);
CREATE INDEX sends_by_batch ON sends (batch_id, at) WHERE batch_id IS NOT NULL;
CREATE INDEX sends_by_group ON sends (group_id, at) WHERE group_id IS NOT NULL;

-- Saved groups (DECISIONS 050): projections of
-- the group commands, rebuilt by replay. Members are bot keys in a JSON array,
-- in the order picked, never resolved when saved. Not named "groups": that
-- is a keyword in SQLite's window functions.
CREATE TABLE agent_groups (
  id            TEXT    PRIMARY KEY, -- id("grp", command id of its first save)
  name          TEXT    NOT NULL,
  members       TEXT    NOT NULL,    -- JSON array of "provider:id", 1 to 10
  note          TEXT    NOT NULL DEFAULT '',
  copied_from   TEXT,                -- 'batch:<id>', or a provider group's bot key
  version       TEXT    NOT NULL,    -- content hash, checked on edits
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL,
  last_used_at  INTEGER,
  archived      INTEGER NOT NULL DEFAULT 0
);
