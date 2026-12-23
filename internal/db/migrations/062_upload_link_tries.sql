-- A link for a deleted collection goes with it, and each link counts how often it was tried.
CREATE TABLE upload_links_new (
    id            INTEGER PRIMARY KEY,
    token_hash    BLOB NOT NULL UNIQUE,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at    INTEGER NOT NULL,
    used_at       INTEGER,
    created_at    INTEGER NOT NULL,
    filename      TEXT NOT NULL DEFAULT '',
    collection_id INTEGER REFERENCES collections(id) ON DELETE CASCADE,
    tries         INTEGER NOT NULL DEFAULT 0
);
INSERT INTO upload_links_new (id, token_hash, user_id, expires_at, used_at, created_at, filename, collection_id)
    SELECT id, token_hash, user_id, expires_at, used_at, created_at, filename, collection_id FROM upload_links;
DROP TABLE upload_links;
ALTER TABLE upload_links_new RENAME TO upload_links;
CREATE INDEX upload_links_expires ON upload_links(expires_at);
