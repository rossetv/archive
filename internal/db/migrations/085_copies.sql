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

-- The entry is of a person whose account is gone. With no user on it, it would read as Archive's own.
ALTER TABLE history ADD COLUMN user_gone INTEGER NOT NULL DEFAULT 0 CHECK (user_gone IN (0, 1));
-- Of the accounts gone by now nothing was kept, so an entry that may be a person's counts as one: taken for
-- Archive's, it would say that a paper was filed, and an answer could then open another to its readers. An
-- undo takes away the mark of a detail set by hand, so any undone entry counts. A batch counts only where a
-- change to an attribute or its values recorded it: any other may be of a reprocessing deleted since.
UPDATE history SET user_gone = 1 WHERE user_id IS NULL AND via_claude = 0 AND (
    undone_at IS NOT NULL OR field IN ('trash', 'restored', 'split')
    OR batch IN (SELECT batch FROM attribute_changes UNION ALL SELECT batch FROM value_changes)
    OR EXISTS (SELECT 1 FROM documents d WHERE d.id = history.document_id AND d.set_by_person & CASE history.field
        WHEN 'title' THEN 1 WHEN 'date' THEN 2 WHEN 'sender' THEN 4 WHEN 'type' THEN 8
        WHEN 'tags' THEN 16 WHEN 'person' THEN 32 WHEN 'note' THEN 64 WHEN 'collection' THEN 128 ELSE 0 END <> 0)
    -- Clearing a deleted attribute took its marks away.
    OR EXISTS (SELECT 1 FROM attributes a WHERE a.key = IIF(history.field = 'tags', 'tag', history.field) AND (a.cleared_at IS NOT NULL
        OR EXISTS (SELECT 1 FROM document_by_hand m WHERE m.document_id = history.document_id AND m.attribute_id = a.id))));
