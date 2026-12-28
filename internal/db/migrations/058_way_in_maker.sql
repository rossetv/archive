-- The people through whose links a way in, a session or a connection of Claude's came about,
-- as a JSON list of their ids; empty when there are none, or none is known.
ALTER TABLE users ADD COLUMN password_origin TEXT NOT NULL DEFAULT '[]';
ALTER TABLE users ADD COLUMN code_origin TEXT NOT NULL DEFAULT '[]';
ALTER TABLE passkeys ADD COLUMN origin TEXT NOT NULL DEFAULT '[]';
ALTER TABLE sessions ADD COLUMN origin TEXT NOT NULL DEFAULT '[]';
ALTER TABLE oauth_codes ADD COLUMN origin TEXT NOT NULL DEFAULT '[]';
ALTER TABLE oauth_tokens ADD COLUMN origin TEXT NOT NULL DEFAULT '[]';
UPDATE sessions SET origin = json_array(link_by) WHERE link_by != 0;
-- Whether a change of access ended how somebody signed in, so that they wait for a new link.
ALTER TABLE users ADD COLUMN sign_in_ended INTEGER NOT NULL DEFAULT 0;
-- The session a passkey was begun in; 0 for none.
ALTER TABLE passkey_ceremonies ADD COLUMN session_id INTEGER NOT NULL DEFAULT 0;
