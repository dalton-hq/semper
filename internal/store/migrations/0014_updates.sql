-- Updates (DECISIONS 149): what changed in the tools Semper connects to and in
-- each agent's setup. A projection, rebuilt by replay: the reducer derives
-- each row from two roster inputs in a row, or from a version input the
-- poller records when a tool's version changes. Information only: an update
-- is never an interrupt and never a notification.
CREATE TABLE updates (
  id          TEXT    PRIMARY KEY,                 -- id("upd", provider, bot, kind, subject id, input seq)
  provider    TEXT    NOT NULL,
  bot_id      TEXT    NOT NULL DEFAULT '',         -- '' for a tool's own update
  kind        TEXT    NOT NULL,                    -- version, renamed, routine_paused... (engine.Update*)
  subject_id  TEXT    NOT NULL DEFAULT '',         -- a routine's id
  subject     TEXT    NOT NULL DEFAULT '',         -- a routine's name
  from_value  TEXT    NOT NULL DEFAULT '',
  to_value    TEXT    NOT NULL DEFAULT '',
  added       TEXT,                                -- a group's members that joined: JSON array of bot ids
  removed     TEXT,                                -- and those that left
  first       INTEGER NOT NULL DEFAULT 0 CHECK (first IN (0, 1)), -- the first version Semper saw: not a change
  at          INTEGER NOT NULL,                    -- when Semper noticed: the input's time
  input_seq   INTEGER NOT NULL,
  ord         INTEGER NOT NULL DEFAULT 0           -- its place among the updates of one input
);
CREATE INDEX updates_by_seq ON updates (input_seq, ord);
CREATE INDEX updates_by_bot ON updates (provider, bot_id, input_seq);

-- How far the person has looked: every update up to this input is seen. One
-- row, moved forward by an updates_seen command, so every app agrees.
CREATE TABLE updates_seen (
  id           INTEGER PRIMARY KEY CHECK (id = 1),
  through_seq  INTEGER NOT NULL,
  at           INTEGER NOT NULL
);
