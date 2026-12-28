-- How a delivery ended, for the API to answer a retried request the same way:
-- accepted, rejected or unknown. NULL while it is still being delivered.
ALTER TABLE outbox ADD COLUMN result TEXT CHECK (result IS NULL OR result IN ('accepted', 'rejected', 'unknown'));
