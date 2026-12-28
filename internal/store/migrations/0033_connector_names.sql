-- 0033: which connection an agent's name belongs to (DECISIONS 313), on the
-- platform where connections are of different makers (/mcp/other): one agent
-- cannot take another's name, and with it the messages that wait for it.
-- Operational state, like connector_grants (0026): never replayed, never an
-- input. A revoked connection's names are free, so its rows need no cleanup.
CREATE TABLE connector_names (
  provider TEXT NOT NULL,
  agent    TEXT NOT NULL,
  grant_id TEXT NOT NULL,
  PRIMARY KEY (provider, agent)
);
