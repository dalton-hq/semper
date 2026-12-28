-- A duty counts its windows from the first one that opens after this time:
-- when it was created, or last changed in a way that moves its windows
-- (ARCHITECTURE 8.4). Unix milliseconds, like every time here.
ALTER TABLE duties ADD COLUMN active_from INTEGER NOT NULL DEFAULT 0;
