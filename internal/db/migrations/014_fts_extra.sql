-- A column for other spellings to be found by (joined numbers and words, type,
-- person, date). FTS5 cannot add a column, so the table is rebuilt; the trigger
-- names it and has to step aside meanwhile.
DROP TRIGGER documents_fts_delete;
CREATE VIRTUAL TABLE fts_new USING fts5(
    title, sender, tags, notes, text, extra,
    tokenize = 'unicode61 remove_diacritics 2',
    prefix = '2 3'
);
INSERT INTO fts_new (rowid, title, sender, tags, notes, text, extra)
    SELECT rowid, title, sender, tags, notes, text, '' FROM fts;
DROP TABLE fts;
ALTER TABLE fts_new RENAME TO fts;
CREATE TRIGGER documents_fts_delete AFTER DELETE ON documents BEGIN
    DELETE FROM fts WHERE rowid BETWEEN old.id * 100000 AND old.id * 100000 + 99999;
END;

-- Documents whose rows still lack their other spellings; emptied in the background.
CREATE TABLE fts_stale (document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE);
INSERT INTO fts_stale (document_id) SELECT id FROM documents;
