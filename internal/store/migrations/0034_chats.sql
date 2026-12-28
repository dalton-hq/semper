-- 0034: an agent's chats (DECISIONS 334). One row per conversation with an
-- agent, or per job it repeats, made from the entries that name one, so a
-- replay rebuilds them. A run belongs to one chat; '' is no chat: an agent
-- with one transcript, or a call that did not say which chat it is from. A
-- message's chat is its run's.
CREATE TABLE chats (
  provider         TEXT    NOT NULL,
  bot_id           TEXT    NOT NULL,
  chat_id          TEXT    NOT NULL,
  kind             TEXT    NOT NULL CHECK (kind IN ('chat', 'job')),
  title            TEXT    NOT NULL DEFAULT '',
  writable         INTEGER NOT NULL DEFAULT 0, -- the person can write in it from Semper
  opened_at        INTEGER NOT NULL,
  last_activity_at INTEGER NOT NULL,
  PRIMARY KEY (provider, bot_id, chat_id)
);
CREATE INDEX chats_by_activity ON chats (provider, bot_id, last_activity_at DESC, chat_id);

ALTER TABLE runs ADD COLUMN chat_id TEXT NOT NULL DEFAULT '';
CREATE INDEX runs_by_chat ON runs (provider, bot_id, chat_id, opened_at DESC);

-- The chat a send is for; '' lets the next chat that checks in take it.
ALTER TABLE sends ADD COLUMN chat_id TEXT NOT NULL DEFAULT '';

-- A check-in: what the person asked for in the agent's own app, as the agent
-- tells it (DECISIONS 335).
ALTER TABLE messages ADD COLUMN asked TEXT NOT NULL DEFAULT '';
