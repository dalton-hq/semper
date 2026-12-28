-- Pinned notes (DECISIONS 110): projections of
-- the note commands, rebuilt by replay. A note goes above the next message
-- Semper sends to each agent in its scope, once per agent.
CREATE TABLE notes (
  id           TEXT    PRIMARY KEY, -- id("note", command id of the pin)
  text         TEXT    NOT NULL,
  scope        TEXT    NOT NULL CHECK (scope IN ('everyone', 'group', 'agents')),
  group_id     TEXT,                -- scope 'group'
  bot_keys     TEXT    NOT NULL DEFAULT '[]', -- scope 'agents': JSON array of "provider:id"
  until        INTEGER,             -- removed at this time by a note_until timer
  pinned_at    INTEGER NOT NULL,
  removed_at   INTEGER,
  removed_why  TEXT                 -- 'removed' by the person, or 'until' its end came
);

-- One row per send that carried a note: queued with the send, delivered when
-- the provider took it, rejected or unknown when it did not or Semper cannot
-- tell. An agent has had a note when one of its rows is queued or delivered.
CREATE TABLE note_deliveries (
  note_id   TEXT    NOT NULL,
  nonce     TEXT    NOT NULL, -- the send's nonce
  provider  TEXT    NOT NULL,
  bot_id    TEXT    NOT NULL,
  state     TEXT    NOT NULL CHECK (state IN ('queued', 'delivered', 'rejected', 'unknown')),
  at        INTEGER NOT NULL, -- when the state last changed
  PRIMARY KEY (note_id, nonce)
);
CREATE INDEX note_deliveries_by_nonce ON note_deliveries (nonce);
