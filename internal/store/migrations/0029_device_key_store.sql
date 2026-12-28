-- Where a paired device's approval key lives, as the device said when it
-- paired (DECISIONS 242, 271): secure_enclave, strongbox, tee or software.
-- Empty: unknown, for a device paired before Semper recorded it or one that
-- did not say, and for one with no approval key. A projection of the
-- device_pair command like the rest of the row: replay fills it.
ALTER TABLE devices ADD COLUMN key_store TEXT NOT NULL DEFAULT ''
  CHECK (key_store IN ('', 'secure_enclave', 'strongbox', 'tee', 'software'));
