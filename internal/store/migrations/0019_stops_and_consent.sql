-- What Semper stopped calling (DECISIONS 180, 181). A projection of its
-- inputs: replay rebuilds it.

-- One row per stop in force. A provider that refused Semper itself stops a
-- kind of call (scope: sends, answers...) or, for a refused read, every call
-- (scope 'all'), until the person turns it back on. The remote switch in
-- Semper's latest release stops every call until a release drops it.
CREATE TABLE provider_stops (
  provider   TEXT    NOT NULL,
  cause      TEXT    NOT NULL CHECK (cause IN ('refused', 'remote')),
  scope      TEXT    NOT NULL,                -- 'all', or the kind of call
  method     TEXT    NOT NULL DEFAULT '',     -- refused: the call the provider refused
  what       TEXT    NOT NULL DEFAULT '',     -- refused: its kind, in words
  status     INTEGER NOT NULL DEFAULT 0,      -- refused: the HTTP status
  message    TEXT    NOT NULL DEFAULT '',     -- refused: what the provider said, scrubbed; remote: the reason given
  since      INTEGER NOT NULL,
  input_seq  INTEGER NOT NULL,
  PRIMARY KEY (provider, cause, scope)
);

-- Not used by this version of Semper. The table stays so that an old database
-- opens.
CREATE TABLE provider_consents (
  provider   TEXT    PRIMARY KEY,
  version    TEXT    NOT NULL,
  given_at   INTEGER NOT NULL,
  input_seq  INTEGER NOT NULL
);
