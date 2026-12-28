-- Not used by this version of Semper. The table stays so that an old database
-- opens.
CREATE TABLE provider_first_uses (
  provider   TEXT    NOT NULL,
  key        TEXT    NOT NULL,
  at         INTEGER NOT NULL,
  input_seq  INTEGER NOT NULL,
  PRIMARY KEY (provider, key)
);
