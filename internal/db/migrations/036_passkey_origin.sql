-- The origin a passkey was last checked at, which shows that the public address is right, port and all.
-- '' means it has not been checked since this was kept.
ALTER TABLE passkeys ADD COLUMN origin TEXT NOT NULL DEFAULT '';
