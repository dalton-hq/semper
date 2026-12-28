-- Where a message came from (DECISIONS 100): the surface the
-- provider says it came through, as it names it ("telegram", "cli", "cron").
-- Empty for the person's own messages from Semper and for providers that do
-- not say. Rebuilt from the raw inputs on replay: Hermes's normalizer
-- version 4 starts the rebuild that fills it for messages read before.
ALTER TABLE messages ADD COLUMN via TEXT NOT NULL DEFAULT '';
