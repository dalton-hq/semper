-- Who wrote a message in a group chat (DECISIONS 124): the member agent's name
-- as the provider gives it, and its id there. Empty outside group chats.
-- Rebuilt from the raw inputs on replay.
ALTER TABLE messages ADD COLUMN author TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN author_id TEXT NOT NULL DEFAULT '';
