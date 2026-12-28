-- A rule by the sender's address. SQLite cannot widen a CHECK, so the table is rebuilt.
CREATE TABLE collection_rules_new (
    id            INTEGER PRIMARY KEY,
    position      INTEGER NOT NULL,
    kind          TEXT NOT NULL CHECK (kind IN ('received_at', 'brought_by', 'ai', 'sender')),
    value         TEXT NOT NULL DEFAULT '',
    collection_id INTEGER NOT NULL REFERENCES collections(id) ON DELETE CASCADE
);
INSERT INTO collection_rules_new (id, position, kind, value, collection_id)
    SELECT id, position, kind, value, collection_id FROM collection_rules;
DROP TABLE collection_rules;
ALTER TABLE collection_rules_new RENAME TO collection_rules;
CREATE INDEX collection_rules_position ON collection_rules(position);

-- The mail's From address, kept only when the mail server vouched for it.
ALTER TABLE documents ADD COLUMN verified_from TEXT NOT NULL DEFAULT '';
