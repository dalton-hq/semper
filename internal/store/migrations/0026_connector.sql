-- The Semper connector's OAuth 2.1 (DECISIONS 200) and OpenAI dots' MCP
-- Events subscriptions (DECISIONS 201). Operational state, like sessions:
-- never rebuilt by replay, never an input. Every token is kept as its
-- SHA-256 only; a subscription's signing secret lives in the OS keychain.

-- An OAuth client: one a platform registered (RFC 7591, 'dcr') or one
-- known by its metadata document's address ('cimd'). Unauthenticated
-- registration is capped and pruned in code.
CREATE TABLE connector_clients (
  client_id      TEXT    PRIMARY KEY,
  provider       TEXT    NOT NULL, -- the platform it registered for
  kind           TEXT    NOT NULL CHECK (kind IN ('dcr', 'cimd')),
  name           TEXT    NOT NULL,
  redirect_uris  TEXT    NOT NULL, -- a JSON array of strings
  created_at     INTEGER NOT NULL
);

-- A connection the person approved in Semper: one platform, one client.
-- Revoking it ends its tokens and its subscriptions at once.
CREATE TABLE connector_grants (
  id             TEXT    PRIMARY KEY,
  provider       TEXT    NOT NULL,
  client_id      TEXT    NOT NULL,
  client_name    TEXT    NOT NULL,
  redirect_host  TEXT    NOT NULL,
  created_at     INTEGER NOT NULL,
  last_used_at   INTEGER,
  revoked_at     INTEGER
);
CREATE INDEX connector_grants_by_provider ON connector_grants (provider, created_at);

-- Access and refresh tokens, by the SHA-256 of the token. A refresh token
-- is used once: used_at is set when it is rotated, and a second use revokes
-- its grant.
CREATE TABLE connector_tokens (
  hash        TEXT    PRIMARY KEY,
  grant_id    TEXT    NOT NULL,
  kind        TEXT    NOT NULL CHECK (kind IN ('access', 'refresh')),
  expires_at  INTEGER NOT NULL,
  used_at     INTEGER
);
CREATE INDEX connector_tokens_by_grant ON connector_tokens (grant_id);

-- An MCP Events subscription (OpenAI dots): where to post, for which agent,
-- under which grant. Its secret is in the keychain under its id.
CREATE TABLE connector_subscriptions (
  id              TEXT    PRIMARY KEY,
  provider        TEXT    NOT NULL,
  grant_id        TEXT    NOT NULL,
  agent           TEXT    NOT NULL,
  event           TEXT    NOT NULL,
  url             TEXT    NOT NULL,
  created_at      INTEGER NOT NULL,
  refresh_before  INTEGER NOT NULL
);
CREATE INDEX connector_subscriptions_by_agent ON connector_subscriptions (provider, agent);

-- A held send (DECISIONS 175) is an outbox result too. 0020 let sends.state
-- say 'held' but left the outbox's CHECK as 0005 made it, so saving a held
-- send failed: the row stayed delivering and the agent never saw the words.
-- SQLite cannot change a CHECK in place, so the outbox is copied into a
-- table that allows it, as 0005 did, with every index the outbox had.
-- Nothing references the outbox.
CREATE TABLE outbox_v26 (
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
  result             TEXT CHECK (result IS NULL OR result IN ('accepted', 'held', 'rejected', 'unknown'))
);
INSERT INTO outbox_v26 (nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, last_error, created_at, updated_at, result)
  SELECT nonce, command_input_seq, client_request_id, provider, bot_id, kind, body, state, attempts, last_error, created_at, updated_at, result FROM outbox;
DROP TABLE outbox;
ALTER TABLE outbox_v26 RENAME TO outbox;
CREATE INDEX outbox_pending ON outbox (state, updated_at);
-- Dropping the old table dropped 0024's index too: the history reads a
-- command's outbox row through it (DECISIONS 207).
CREATE INDEX outbox_by_input ON outbox (command_input_seq);
