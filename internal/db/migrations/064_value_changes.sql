-- Every rename, merge and delete of a sender, type, tag or person, kept so that it can be undone.
-- batch is also on the history rows the change wrote.
CREATE TABLE value_changes (
    id         INTEGER PRIMARY KEY,
    batch      TEXT NOT NULL UNIQUE,
    at         INTEGER NOT NULL,
    user_id    INTEGER REFERENCES users(id) ON DELETE SET NULL,
    via_claude INTEGER NOT NULL CHECK (via_claude IN (0, 1)),
    kind       TEXT NOT NULL CHECK (kind IN ('sender', 'type', 'tag', 'person')),
    action     TEXT NOT NULL CHECK (action IN ('rename', 'merge', 'delete', 'undo')),
    old_id     INTEGER NOT NULL,
    old_name   TEXT NOT NULL,
    new_id     INTEGER,
    new_name   TEXT,
    documents  INTEGER NOT NULL,
    undone_at  INTEGER
);
CREATE INDEX value_changes_user ON value_changes(user_id, at);
