-- How long a session runs from when its expiry last moved.
ALTER TABLE sessions ADD COLUMN lifetime INTEGER NOT NULL DEFAULT 0;
UPDATE sessions SET lifetime = expires_at - last_seen;
