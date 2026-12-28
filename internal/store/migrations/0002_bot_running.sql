-- The list of agents says whether one is running a turn now (DECISIONS 033).
-- It feeds the bot's health: a running agent is working.
ALTER TABLE bots ADD COLUMN running INTEGER NOT NULL DEFAULT 0;
