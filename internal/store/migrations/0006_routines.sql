-- Routines: what runs an agent on its own, as the roster says (DECISIONS 086,
-- 089). A JSON array of provider.Routine, rebuilt from the roster inputs on
-- replay. Claude's scheduled deployments, Claude Desktop's
-- local tasks and Hermes's cron jobs fill it.
--
-- The outbox keeps the table 0005 made. Run now, Pause and Resume are verbs
-- of its `action` kind, so no kind is added and the table is not copied.
ALTER TABLE bots ADD COLUMN routines TEXT NOT NULL DEFAULT '[]';
