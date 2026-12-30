-- Two scans of one paper: what each paper's text was found to be, and the pairs a person is asked about.
CREATE TABLE copy_prints (
    document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
    print       BLOB NOT NULL
);

-- A paper that waits, unfiled, for the answer.
ALTER TABLE documents ADD COLUMN held INTEGER NOT NULL DEFAULT 0 CHECK (held IN (0, 1));
CREATE INDEX documents_held ON documents(held) WHERE held = 1;
-- The status counts read held too.
DROP INDEX documents_facets;
CREATE INDEX documents_facets ON documents(trashed_at, status, collection_id, type_id, sender_id, doc_date, owner_id, awaiting_rules, created_at, held);

-- Ids are not reused: history entries name a pair by its id.
CREATE TABLE copy_pairs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    old_id      INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    new_id      INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    asks_id     INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    state       TEXT NOT NULL CHECK (state IN ('finding', 'open', 'answered', 'gone')),
    look        TEXT, -- NULL while finding
    answer      TEXT CHECK (answer IN ('new', 'old', 'both')),
    answered_at INTEGER,
    undo        TEXT,
    created_at  INTEGER NOT NULL,
    UNIQUE (old_id, new_id),
    CHECK (old_id <> new_id)
);
CREATE INDEX copy_pairs_new ON copy_pairs(new_id);
CREATE INDEX copy_pairs_asks ON copy_pairs(asks_id) WHERE state IN ('finding', 'open');
CREATE INDEX copy_pairs_state ON copy_pairs(state);

-- The papers already here are compared once. Each goes from here once it was looked at.
CREATE TABLE copy_check_due (document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE);
INSERT INTO copy_check_due SELECT id FROM documents;

-- A second hash of a PDF, leaving out what a re-save changes: NULL is not worked
-- out, and a version alone, as '1:', that it gives none.
ALTER TABLE documents ADD COLUMN stamp_sha TEXT;
CREATE INDEX documents_stamp ON documents(stamp_sha);

-- ai_use takes any way, so that a new one needs no rebuild.
CREATE TABLE ai_use_new (
    provider      TEXT NOT NULL,
    model         TEXT NOT NULL,
    way           TEXT NOT NULL,
    calls         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    input_tokens  INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    PRIMARY KEY (provider, model, way)
) WITHOUT ROWID;
INSERT INTO ai_use_new SELECT * FROM ai_use;
DROP TABLE ai_use;
ALTER TABLE ai_use_new RENAME TO ai_use;
