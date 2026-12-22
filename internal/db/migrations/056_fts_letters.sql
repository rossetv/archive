-- Every document is indexed again, in the background: for letters such as ł and
-- ß typed plainly, amounts, words broken over lines, file names and subjects.
INSERT OR IGNORE INTO fts_stale (document_id) SELECT id FROM documents;
