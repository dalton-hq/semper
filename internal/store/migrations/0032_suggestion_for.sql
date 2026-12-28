-- 0032: a suggested task can be for another agent (DECISIONS 307): the name
-- the agent gave, in its own words. Empty: the task is its own.

ALTER TABLE suggestions ADD COLUMN for_agent TEXT NOT NULL DEFAULT '';
