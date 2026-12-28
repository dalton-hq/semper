-- Official mode for Grok Bot (DECISIONS 175): agents report to Semper through
-- its MCP server, and what the person writes back waits in Semper until the
-- agent picks it up, unless its webhook routine took it.
--
-- messages.held: the person's message to such an agent, waiting in Semper.
-- sends.state 'held': a send Semper keeps for the agent instead of
-- delivering it. SQLite cannot change a CHECK in place, so sends is copied
-- into a table that allows it, with its indexes. Projections: replay
-- rebuilds them.
ALTER TABLE messages ADD COLUMN held INTEGER NOT NULL DEFAULT 0;
CREATE INDEX messages_held ON messages (provider, bot_id, at) WHERE held = 1;

CREATE TABLE sends_v18 (
  nonce              TEXT    PRIMARY KEY,
  client_request_id  TEXT,
  provider           TEXT    NOT NULL,
  bot_id             TEXT    NOT NULL,
  state              TEXT    NOT NULL CHECK (state IN ('queued', 'accepted', 'held', 'rejected', 'unknown')),
  error              TEXT,
  run_id             TEXT,
  batch_id           TEXT,
  group_id           TEXT,
  text               TEXT    NOT NULL DEFAULT '',
  at                 INTEGER NOT NULL,
  attachments        TEXT
);
INSERT INTO sends_v18 (nonce, client_request_id, provider, bot_id, state, error, run_id, batch_id, group_id, text, at, attachments)
  SELECT nonce, client_request_id, provider, bot_id, state, error, run_id, batch_id, group_id, text, at, attachments FROM sends;
DROP TABLE sends;
ALTER TABLE sends_v18 RENAME TO sends;
CREATE INDEX sends_by_batch ON sends (batch_id, at) WHERE batch_id IS NOT NULL;
CREATE INDEX sends_by_group ON sends (group_id, at) WHERE group_id IS NOT NULL;
