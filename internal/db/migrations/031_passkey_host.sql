-- A passkey works only at the host name it was made for. '' means unknown: the public address may have moved
-- since an existing one was made, so its next use says.
ALTER TABLE passkeys ADD COLUMN host TEXT NOT NULL DEFAULT '';
