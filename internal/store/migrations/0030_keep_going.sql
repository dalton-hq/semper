-- Keep going (DECISIONS 288 to 293): per agent, the
-- person's switch and cap, and what Semper decided to send next. Projections of
-- the inputs, rebuilt by replay: the switch is a command, every send Keep going
-- makes is a send command, and time comes from clock inputs only.

-- One row per agent the person ever switched on.
CREATE TABLE keep_going (
  provider       TEXT    NOT NULL,
  bot_id         TEXT    NOT NULL,
  on_            INTEGER NOT NULL CHECK (on_ IN (0, 1)),
  cap            INTEGER NOT NULL CHECK (cap BETWEEN 1 AND 50),
  time_zone      TEXT    NOT NULL DEFAULT 'UTC', -- the person's: the day the cap counts
  changed_at     INTEGER NOT NULL,               -- turned on or off, by the person or a Stop
  off            TEXT    NOT NULL DEFAULT '' CHECK (off IN ('', 'stop', 'stop_all', 'errors', 'cannot')),
  off_detail     TEXT    NOT NULL DEFAULT '',
  day            TEXT    NOT NULL DEFAULT '',    -- YYYY-MM-DD in time_zone: the day starts counts
  starts         INTEGER NOT NULL DEFAULT 0,     -- starts on that day, sent or refused
  last_start_at  INTEGER,
  errors         INTEGER NOT NULL DEFAULT 0,     -- starts in a row that ended in an error
  rest           TEXT    NOT NULL DEFAULT '' CHECK (rest IN ('', 'cap', 'no_tasks', 'own_words', 'no_answer')),
  rest_at        INTEGER,
  rest_until     INTEGER,                        -- cap: when the person's day ends
  step           TEXT,                           -- JSON: the newest step that starts work
  poke           TEXT,                           -- JSON: the newest nudge or unanswered
  progress_at    INTEGER,                        -- the agent's newest own entry
  nudged_run     TEXT    NOT NULL DEFAULT '',    -- the run it nudged: once per run
  stuck_run      TEXT    NOT NULL DEFAULT '',
  stuck_since    INTEGER,
  wake_at        INTEGER,                        -- when the timers reactor looks again
  updated_at     INTEGER NOT NULL,
  PRIMARY KEY (provider, bot_id)
);

-- A send Keep going made, and the message it became: the step kind.
ALTER TABLE sends ADD COLUMN keep_going TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN keep_going TEXT NOT NULL DEFAULT '';

-- When Keep going acted on an ask once, after it waited (DECISIONS 291): a
-- reminder to the person for an approval, a word to the agent for a question.
ALTER TABLE interrupts ADD COLUMN reminded_at INTEGER;
