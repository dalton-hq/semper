-- 0036: what a Semper bot remembers from one chat to the next (DECISIONS 380):
-- one short note a bot, a line a thing. Every change is a row with the whole
-- note after it, so the person sees what it was before. Like the other tables
-- of the bots (0035), only internal/bots writes it, and no replay touches it.

CREATE TABLE semper_bot_memory (
  bot_id     TEXT    NOT NULL,
  version    INTEGER NOT NULL,              -- grows with every change; the largest is the note now
  body       TEXT    NOT NULL,
  by_person  INTEGER NOT NULL DEFAULT 0,    -- else the bot
  had_read   TEXT    NOT NULL DEFAULT '[]', -- JSON: what the bot had read in that chat, by name
  at         INTEGER NOT NULL,
  PRIMARY KEY (bot_id, version)
);

-- The version of the note a conversation has been given.
ALTER TABLE semper_bot_sessions ADD COLUMN memory_seen INTEGER NOT NULL DEFAULT 0;

-- What a conversation began with is read only while it can go on, and only the
-- newest of a chat can. It is some 40 KB, for each run of a job (DECISIONS 393):
-- internal/bots empties it when the next one begins, and here for those before.
UPDATE semper_bot_sessions AS s SET setup = '{}' WHERE state = 'idle' AND rowid != (SELECT n.rowid FROM semper_bot_sessions n
  WHERE n.bot_id = s.bot_id AND n.chat_id = s.chat_id ORDER BY n.created_at DESC, n.rowid DESC LIMIT 1);

-- A bot's newest runs, and the files and the messages of one chat, without
-- reading a year of runs.
CREATE INDEX semper_bot_sessions_by_job ON semper_bot_sessions (bot_id, job, created_at);
CREATE INDEX semper_bot_entries_with_files ON semper_bot_entries (bot_id, json_extract(body, '$.chat.id'), rev)
  WHERE json_extract(body, '$.files') IS NOT NULL;
CREATE INDEX semper_bot_entries_messages ON semper_bot_entries (bot_id, json_extract(body, '$.chat.id'), rev)
  WHERE json_extract(body, '$.kind') = 'message';
