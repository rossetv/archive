-- Other spellings to be found by (joined numbers and words, type, person, date),
-- one row per row of fts with the same rowid. A table of its own, so that an
-- upgrade leaves fts as it is and the server can answer straight away.
CREATE VIRTUAL TABLE fts_extra USING fts5(
    extra,
    content = '', contentless_delete = 1,
    tokenize = 'unicode61 remove_diacritics 2',
    prefix = '2 3'
);
CREATE TRIGGER documents_fts_extra_delete AFTER DELETE ON documents BEGIN
    DELETE FROM fts_extra WHERE rowid BETWEEN old.id * 100000 AND old.id * 100000 + 99999;
END;

-- Documents whose other spellings are still to be written, in the background.
CREATE TABLE fts_stale (document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE);
INSERT INTO fts_stale (document_id) SELECT id FROM documents;
