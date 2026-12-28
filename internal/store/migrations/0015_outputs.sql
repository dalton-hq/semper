-- What agents made and linked, to list and search (DECISIONS 152): the line
-- a link sat in, whether a report named it, and newest first across agents.
-- A replay fills the new columns from the inputs.
ALTER TABLE artifacts ADD COLUMN context TEXT NOT NULL DEFAULT '';
ALTER TABLE artifacts ADD COLUMN source  TEXT NOT NULL DEFAULT 'message' CHECK (source IN ('receipt', 'message'));
CREATE INDEX artifacts_by_at ON artifacts (at DESC);
