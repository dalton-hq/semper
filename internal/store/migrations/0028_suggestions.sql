-- Suggested tasks (DECISIONS 260 to 265): what an
-- agent suggests it could take on next, through the connector's semper_suggest
-- or read from its reply to the person's Suggest tasks. Projections of the
-- inputs, rebuilt by replay: the tool call and the reply are raw entries, Start
-- is a send, Dismiss is a local command.

-- One row per suggestion, dismissed and started ones too.
CREATE TABLE suggestions (
  id            TEXT    PRIMARY KEY,     -- id("sug", provider, bot, entry id, n)
  provider      TEXT    NOT NULL,
  bot_id        TEXT    NOT NULL,
  title         TEXT    NOT NULL,        -- 1 to 120 characters, the agent's words
  why           TEXT    NOT NULL DEFAULT '', -- up to 280
  source        TEXT    NOT NULL CHECK (source IN ('tool', 'reply')),
  entry_id      TEXT    NOT NULL,        -- the call or the reply it came from, the newest
  run_id        TEXT,                    -- the run that entry is in
  author        TEXT    NOT NULL DEFAULT '', -- the member who wrote it, in a group chat
  state         TEXT    NOT NULL CHECK (state IN ('open', 'started', 'dismissed')),
  at            INTEGER NOT NULL,        -- when it was suggested: the newest time
  input_seq     INTEGER NOT NULL,        -- the input that first suggested it
  place         INTEGER NOT NULL DEFAULT 0, -- its place among that entry's tasks
  started_at    INTEGER,
  start_nonce   TEXT,                    -- the send Start made
  start_run_id  TEXT,                    -- the run that send landed in
  start_error   TEXT,                    -- why that send was refused; it is open again
  dismissed_at  INTEGER,
  updated_at    INTEGER NOT NULL
);
CREATE INDEX suggestions_by_bot ON suggestions (provider, bot_id, state);
CREATE INDEX suggestions_by_nonce ON suggestions (start_nonce) WHERE start_nonce IS NOT NULL;

-- One row per Suggest tasks the person sent: where its answer is read from.
CREATE TABLE suggest_asks (
  nonce       TEXT    PRIMARY KEY,       -- the send that asked
  provider    TEXT    NOT NULL,
  bot_id      TEXT    NOT NULL,
  run_id      TEXT,                      -- the run the send landed in, once seen
  state       TEXT    NOT NULL CHECK (state IN ('asked', 'read', 'own_words', 'not_sent')),
  found       INTEGER NOT NULL DEFAULT 0, -- suggestions it brought
  reading     INTEGER NOT NULL DEFAULT 1 CHECK (reading IN (0, 1)), -- its reply is still read: nothing newer from the person in its run
  asked_at    INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX suggest_asks_by_run ON suggest_asks (run_id) WHERE run_id IS NOT NULL;
CREATE INDEX suggest_asks_by_bot ON suggest_asks (provider, bot_id, asked_at);

-- A send that asks for suggestions, or that starts one.
ALTER TABLE sends ADD COLUMN suggest INTEGER NOT NULL DEFAULT 0 CHECK (suggest IN (0, 1));
ALTER TABLE sends ADD COLUMN suggestion_id TEXT;
