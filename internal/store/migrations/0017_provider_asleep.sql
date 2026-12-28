-- A provider's agents can be asleep, and Semper leaves them so until one runs
-- or the person acts. A quiet state, not degraded. SQLite cannot change a CHECK in place, so the
-- table is copied into one that allows it. A projection: replay rebuilds it.
CREATE TABLE provider_state_v16 (
  provider    TEXT    PRIMARY KEY,
  health      TEXT    NOT NULL DEFAULT 'disconnected' CHECK (health IN ('ok', 'degraded', 'auth_expired', 'asleep', 'disconnected')),
  reason      TEXT,
  since       INTEGER,
  last_ok_at  INTEGER
);
INSERT INTO provider_state_v16 (provider, health, reason, since, last_ok_at)
  SELECT provider, health, reason, since, last_ok_at FROM provider_state;
DROP TABLE provider_state;
ALTER TABLE provider_state_v16 RENAME TO provider_state;
