-- The connector's connection log (DECISIONS 299): what happened to each
-- platform's connections, so the person can review it after a restart.
-- Operational state, like connector_grants (0026): written by the OAuth
-- server, the door and the daemon, never replayed, never an input. It keeps
-- no token, code or match word: only Semper's own words, the client's name
-- and hosts.
CREATE TABLE connector_log (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  provider  TEXT    NOT NULL,              -- '' for the door: a path no platform has
  kind      TEXT    NOT NULL CHECK (kind IN ('request', 'connected', 'revoked', 'address', 'refused', 'unused')),
  outcome   TEXT    NOT NULL DEFAULT '',   -- a request's outcome, or why a call was refused
  client    TEXT    NOT NULL DEFAULT '',   -- the client's name, as it registered
  host      TEXT    NOT NULL DEFAULT '',   -- where it sends the person back, or the new address
  from_host TEXT    NOT NULL DEFAULT '',   -- an address change: the old address
  agent     TEXT    NOT NULL DEFAULT '',   -- a refused call: the agent's name, when Semper keeps it
  tool      TEXT    NOT NULL DEFAULT '',   -- a refused call: the tool
  words     TEXT    NOT NULL DEFAULT '',   -- what happened, in Semper's words
  ref       TEXT    NOT NULL DEFAULT '',   -- what it is about: a request, a connection, a change
  at        INTEGER NOT NULL,
  last_at   INTEGER NOT NULL,              -- the same refusal seen again: the last time
  count     INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX connector_log_provider ON connector_log (provider, id);
CREATE UNIQUE INDEX connector_log_ref ON connector_log (provider, kind, ref) WHERE ref != '';

-- When an agent that reports to Semper picked up the person's message
-- (DECISIONS 300). Rebuilt by replay from the pickup's own time.
ALTER TABLE messages ADD COLUMN handed_at INTEGER;
