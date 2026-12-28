-- A thread easy to read and to search (DECISIONS 214 to 217). Every column is
-- a projection the reducer writes, so a replay rebuilds it.

-- The tool steps an entry shows (DECISIONS 215): a JSON array of fact.Step,
-- the tool's name, what it touched, and how it ended. NULL for an entry that
-- is not a tool step, and for every provider that shares none.
ALTER TABLE messages ADD COLUMN steps TEXT;

-- What a run used, as the provider reported it (DECISIONS 217): a JSON
-- engine.RunUsage of token counts. NULL when the provider reported nothing.
ALTER TABLE runs ADD COLUMN usage TEXT;

-- What started a run, by name, when Semper can tell (DECISIONS 216): a JSON
-- engine.RunStarter, a routine today and a hook once hooks land. NULL when
-- Semper cannot match the run to one.
ALTER TABLE runs ADD COLUMN started_by TEXT;

-- Words in run reports, for search inside a thread (DECISIONS 214). A
-- report's summary is not in any message (the receipt block is cut from the
-- text), so it has its own index, made like messages_fts (migration 0016):
-- external content, kept by triggers, Porter stemming.
CREATE VIRTUAL TABLE runs_fts USING fts5(
  summary,
  content = 'runs',
  content_rowid = 'rowid',
  tokenize = 'porter unicode61'
);

CREATE TRIGGER runs_fts_insert AFTER INSERT ON runs BEGIN
  INSERT INTO runs_fts (rowid, summary) VALUES (new.rowid, new.summary);
END;

CREATE TRIGGER runs_fts_delete AFTER DELETE ON runs BEGIN
  INSERT INTO runs_fts (runs_fts, rowid, summary) VALUES ('delete', old.rowid, old.summary);
END;

CREATE TRIGGER runs_fts_update AFTER UPDATE OF summary ON runs BEGIN
  INSERT INTO runs_fts (runs_fts, rowid, summary) VALUES ('delete', old.rowid, old.summary);
  INSERT INTO runs_fts (rowid, summary) VALUES (new.rowid, new.summary);
END;

-- The runs already read.
INSERT INTO runs_fts (runs_fts) VALUES ('rebuild');
