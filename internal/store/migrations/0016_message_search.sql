-- Words in messages, for Ask Semper's model to search (DECISIONS 159): an
-- FTS5 index over messages.text, kept by triggers, so the reducer and the
-- writer do not change. It holds no copy of the text (external content), so
-- it costs the index only. Porter stems words, so "launching" finds
-- "launch". A replay deletes and inserts messages, and the triggers follow.
CREATE VIRTUAL TABLE messages_fts USING fts5(
  text,
  content = 'messages',
  content_rowid = 'rowid',
  tokenize = 'porter unicode61'
);

CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts (rowid, text) VALUES (new.rowid, new.text);
END;

CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts (messages_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
END;

CREATE TRIGGER messages_fts_update AFTER UPDATE OF text ON messages BEGIN
  INSERT INTO messages_fts (messages_fts, rowid, text) VALUES ('delete', old.rowid, old.text);
  INSERT INTO messages_fts (rowid, text) VALUES (new.rowid, new.text);
END;

-- The messages already read.
INSERT INTO messages_fts (messages_fts) VALUES ('rebuild');
