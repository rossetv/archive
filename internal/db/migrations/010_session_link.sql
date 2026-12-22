-- A session started from an admin's passkey link may only add a passkey and set up an authenticator.
ALTER TABLE sessions ADD COLUMN link INTEGER NOT NULL DEFAULT 0;
