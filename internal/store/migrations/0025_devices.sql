-- Phones and other computers paired with this Semper (DECISIONS
-- 222). A projection of the device_pair and device_revoke commands,
-- rebuilt by replay. Only public keys: the device's TLS key is known by its
-- hash, and its approval key is public. No secret is kept here.
CREATE TABLE devices (
  id            TEXT    PRIMARY KEY,     -- id("dev", key_hash)
  name          TEXT    NOT NULL,        -- what it calls itself
  platform      TEXT    NOT NULL CHECK (platform IN ('ios', 'android', 'macos', 'windows', 'linux')),
  key_hash      TEXT    NOT NULL UNIQUE, -- SHA-256 of its TLS public key (SPKI DER), base64url
  approval_key  BLOB,                    -- its P-256 approval key, PKIX DER; NULL: it cannot answer asks
  paired_at     INTEGER NOT NULL,        -- the pairing input's time
  revoked_at    INTEGER,                 -- NULL while paired
  input_seq     INTEGER NOT NULL         -- the input that paired it
);
