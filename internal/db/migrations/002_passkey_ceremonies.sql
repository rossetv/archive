ALTER TABLE passkeys ADD COLUMN flags       INTEGER NOT NULL DEFAULT 0;
ALTER TABLE passkeys ADD COLUMN aaguid      BLOB;
ALTER TABLE passkeys ADD COLUMN transports  TEXT NOT NULL DEFAULT '';

-- A begun registration, sign-in or step-up, held until its finish call.
CREATE TABLE passkey_ceremonies (
    id         INTEGER PRIMARY KEY,
    key_hash   BLOB NOT NULL UNIQUE,
    kind       TEXT NOT NULL CHECK (kind IN ('register', 'login', 'stepup')),
    user_id    INTEGER REFERENCES users(id) ON DELETE CASCADE,
    action     TEXT NOT NULL DEFAULT '',
    data       TEXT NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX passkey_ceremonies_expires ON passkey_ceremonies(expires_at);
