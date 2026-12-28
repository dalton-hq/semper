-- 0035: Semper bots (DECISIONS 339 to 344): the bots Semper runs itself, on
-- this computer. These tables are the runtime's own, like a provider's
-- database: they are no projection, a replay never touches them, and only
-- internal/bots writes them. What the bots say and do reaches the engine the
-- way every provider's does, as raw entries the adapter reads.

CREATE TABLE semper_bots (
  id            TEXT    PRIMARY KEY,
  name          TEXT    NOT NULL,
  job           TEXT    NOT NULL,             -- what it is for, in the person's words
  model         TEXT    NOT NULL DEFAULT '',  -- a Claude model; '' on a model on this computer
  schedule      TEXT    NOT NULL DEFAULT '',  -- 5-field cron; '' runs only when written to
  time_zone     TEXT    NOT NULL DEFAULT '',
  paused        INTEGER NOT NULL DEFAULT 0,   -- its schedule is paused
  last_due_at   INTEGER,                      -- the last scheduled time that ran or was skipped
  web           INTEGER NOT NULL DEFAULT 0,   -- it may search and read the web, through Anthropic
  sees_bots     INTEGER NOT NULL DEFAULT 0,   -- it may read what the other agents did, in Semper
  connectors    TEXT    NOT NULL DEFAULT '[]',-- the connectors it may use, by id
  daily_tokens  INTEGER NOT NULL,             -- it stops for the day past this many
  archived      INTEGER NOT NULL DEFAULT 0,
  version       INTEGER NOT NULL DEFAULT 1,   -- grows with every save
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL
);

-- One conversation with the model. A chat has one; a scheduled job's chat has
-- one per run. What the model was told when it began (setup) stays as it was:
-- the messages are only ever added to.
CREATE TABLE semper_bot_sessions (
  id          TEXT    PRIMARY KEY,
  bot_id      TEXT    NOT NULL,
  chat_id     TEXT    NOT NULL,
  title       TEXT    NOT NULL DEFAULT '',
  job         INTEGER NOT NULL DEFAULT 0,
  state       TEXT    NOT NULL CHECK (state IN ('idle', 'working', 'waiting')),
  setup       TEXT    NOT NULL,              -- JSON: where, model, instructions, tools
  calls       TEXT    NOT NULL DEFAULT '[]', -- JSON: the last turn's tool calls, and how each stands
  said        TEXT    NOT NULL DEFAULT '[]', -- JSON: the person's words the model has not had yet
  container   TEXT    NOT NULL DEFAULT '',   -- JSON: Anthropic's container for its web tools
  turns       INTEGER NOT NULL DEFAULT 0,    -- model turns in the run that is on
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX semper_bot_sessions_by_chat ON semper_bot_sessions (bot_id, chat_id, created_at);
CREATE INDEX semper_bot_sessions_open ON semper_bot_sessions (state) WHERE state != 'idle';

-- The conversation as the model's API takes it, message by message, exactly
-- as sent and received.
CREATE TABLE semper_bot_messages (
  session_id  TEXT    NOT NULL,
  n           INTEGER NOT NULL,
  body        TEXT    NOT NULL,
  PRIMARY KEY (session_id, n)
);

-- What Semper reads from a bot, as a provider would give it. A changed entry,
-- such as an answered question, gets a new rev, so a reader that knows the
-- last rev it saw misses nothing.
CREATE TABLE semper_bot_entries (
  rev       INTEGER PRIMARY KEY AUTOINCREMENT,
  bot_id    TEXT    NOT NULL,
  entry_id  TEXT    NOT NULL,
  nonce     TEXT    NOT NULL DEFAULT '',     -- a message from Semper: its send
  body      TEXT    NOT NULL,
  UNIQUE (bot_id, entry_id)
);
CREATE INDEX semper_bot_entries_by_bot ON semper_bot_entries (bot_id, rev);
CREATE INDEX semper_bot_entries_by_nonce ON semper_bot_entries (nonce) WHERE nonce != '';

-- A remote MCP server the person added for their bots. Its token or sign-in
-- is in the OS keychain, never here.
CREATE TABLE semper_bot_connectors (
  id          TEXT    PRIMARY KEY,
  name        TEXT    NOT NULL,
  url         TEXT    NOT NULL,
  auth        TEXT    NOT NULL CHECK (auth IN ('none', 'token', 'oauth')),
  ask_all     INTEGER NOT NULL DEFAULT 0,    -- ask before every tool, not only those that change something
  tools       TEXT    NOT NULL DEFAULT '[]', -- JSON: its tools as it last listed them
  checked_at  INTEGER,
  created_at  INTEGER NOT NULL
);

-- What each bot used, by the day on this computer's clock.
CREATE TABLE semper_bot_days (
  bot_id  TEXT    NOT NULL,
  day     TEXT    NOT NULL, -- 2026-12-27
  tokens  INTEGER NOT NULL,
  PRIMARY KEY (bot_id, day)
);
