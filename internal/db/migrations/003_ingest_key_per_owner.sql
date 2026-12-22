-- ingest_key is unique per owner, so one mail reaching two users ingests for both.
CREATE TABLE documents_new (
    id                  INTEGER PRIMARY KEY,
    collection_id       INTEGER NOT NULL REFERENCES collections(id) ON DELETE RESTRICT,
    owner_id            INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    title               TEXT NOT NULL DEFAULT '',
    doc_date            TEXT CHECK (doc_date IS NULL OR doc_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
    sender_id           INTEGER REFERENCES senders(id) ON DELETE SET NULL,
    type_id             INTEGER REFERENCES types(id) ON DELETE SET NULL,
    person_id           INTEGER REFERENCES people(id) ON DELETE SET NULL,
    note                TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'processing' CHECK (status IN ('processing', 'ready', 'needs_look')),
    step                TEXT NOT NULL DEFAULT '',
    reason              TEXT NOT NULL DEFAULT '',
    filename            TEXT NOT NULL DEFAULT '',
    mime                TEXT NOT NULL DEFAULT '',
    sha256              TEXT NOT NULL CHECK (length(sha256) = 64),
    size                INTEGER NOT NULL DEFAULT 0 CHECK (size >= 0),
    pages               INTEGER NOT NULL DEFAULT 0 CHECK (pages >= 0),
    source              TEXT NOT NULL CHECK (source IN ('upload', 'email', 'claude')),
    source_detail       TEXT NOT NULL DEFAULT '',
    received_at_address TEXT NOT NULL DEFAULT '',
    ingest_key          TEXT,
    set_by_person       INTEGER NOT NULL DEFAULT 0 CHECK (set_by_person >= 0),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    trashed_at          INTEGER,
    trashed_by          INTEGER REFERENCES users(id) ON DELETE SET NULL,
    trashed_via_claude  INTEGER NOT NULL DEFAULT 0 CHECK (trashed_via_claude IN (0, 1)),
    UNIQUE (owner_id, ingest_key)
);

INSERT INTO documents_new (id, collection_id, owner_id, title, doc_date, sender_id, type_id, person_id, note, status, step, reason, filename, mime, sha256, size, pages, source, source_detail, received_at_address, ingest_key, set_by_person, created_at, updated_at, trashed_at, trashed_by, trashed_via_claude)
    SELECT id, collection_id, owner_id, title, doc_date, sender_id, type_id, person_id, note, status, step, reason, filename, mime, sha256, size, pages, source, source_detail, received_at_address, ingest_key, set_by_person, created_at, updated_at, trashed_at, trashed_by, trashed_via_claude FROM documents;

DROP TABLE documents;
ALTER TABLE documents_new RENAME TO documents;

CREATE INDEX documents_scope    ON documents(trashed_at, collection_id, doc_date);
CREATE INDEX documents_owner    ON documents(owner_id, trashed_at);
CREATE INDEX documents_sha256   ON documents(sha256);
CREATE INDEX documents_status   ON documents(status);
CREATE INDEX documents_created  ON documents(created_at);
CREATE INDEX documents_sender   ON documents(sender_id);
CREATE INDEX documents_type     ON documents(type_id);
CREATE INDEX documents_person   ON documents(person_id);
CREATE INDEX documents_trashed_by ON documents(trashed_by);

-- A migration that rebuilds documents must recreate this trigger.
CREATE TRIGGER documents_fts_delete AFTER DELETE ON documents BEGIN
    DELETE FROM fts WHERE rowid BETWEEN old.id * 100000 AND old.id * 100000 + 99999;
END;
