-- Whose link a password, an authenticator code or a passkey was set up through; 0 when nobody's, or not known.
ALTER TABLE users ADD COLUMN password_by INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN code_by INTEGER NOT NULL DEFAULT 0;
ALTER TABLE passkeys ADD COLUMN made_by INTEGER NOT NULL DEFAULT 0;
-- The session a passkey was begun in; 0 for none.
ALTER TABLE passkey_ceremonies ADD COLUMN session_id INTEGER NOT NULL DEFAULT 0;
