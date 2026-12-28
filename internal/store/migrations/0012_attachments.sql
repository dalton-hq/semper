-- Files sent with a message (DECISIONS 133). The bytes live in the Semper home,
-- under attachments/, by their SHA-256; these columns keep only what names
-- them: a JSON array of {id, name, mime, size, width, height}, or NULL.
-- Derived like the rest of both tables: the send command input carries the
-- list, so `semper replay` rebuilds it, and a message takes it from the send
-- its nonce matches or from its own entry (Claude's image and
-- document blocks).
ALTER TABLE sends ADD COLUMN attachments TEXT;
ALTER TABLE messages ADD COLUMN attachments TEXT;
