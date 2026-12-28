-- Not used by this version of Semper. An older one kept a choice per provider
-- here. The table stays so that an old database opens.
CREATE TABLE send_modes (
  provider         TEXT    PRIMARY KEY,
  mode             TEXT    NOT NULL CHECK (mode IN ('app', 'direct')),
  warning_version  INTEGER NOT NULL DEFAULT 0,
  at               INTEGER NOT NULL,
  input_seq        INTEGER NOT NULL
);
