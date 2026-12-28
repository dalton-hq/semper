-- Favorites (DECISIONS 114): a projection of the favorite commands, rebuilt by
-- replay. One row per agent or saved group ever starred. Unstarring keeps the
-- row with starred = 0, so a later star puts it last again. A star stays when
-- its agent leaves its provider or its group is archived: the app leaves those
-- out of Favorites until they come back.
CREATE TABLE favorites (
  kind         TEXT    NOT NULL CHECK (kind IN ('agent', 'group')),
  ref          TEXT    NOT NULL,                             -- an agent's "provider:id", or a group's id
  starred      INTEGER NOT NULL CHECK (starred IN (0, 1)),
  starred_at   INTEGER NOT NULL,                             -- when it was last starred
  starred_seq  INTEGER NOT NULL,                             -- the input that starred it: Favorites' order
  updated_at   INTEGER NOT NULL,
  PRIMARY KEY (kind, ref)
);
