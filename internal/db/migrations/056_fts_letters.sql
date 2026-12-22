-- Other spellings now hold letters such as ł and ß in plain form; every
-- document is indexed again, in the background.
INSERT OR IGNORE INTO fts_stale (document_id) SELECT id FROM documents;
