-- Where the words in a send came from, when the person handed them from one
-- agent to another with "Send to…" (DECISIONS 210): a JSON array of
-- {provider, bot_id, run_id, entry_id, kind, at, url, interrupt_id}, or NULL.
-- Derived like the rest of both tables: the send command input carries the
-- list, so `semper replay` rebuilds it, and the person's message takes it
-- from the send its nonce matches. The partial index keeps the lookup by
-- source run (engine.HandoffsFrom) to the few sends that have one.
ALTER TABLE sends ADD COLUMN handoffs TEXT;
ALTER TABLE messages ADD COLUMN handoffs TEXT;
CREATE INDEX sends_with_handoffs ON sends (at) WHERE handoffs IS NOT NULL;
