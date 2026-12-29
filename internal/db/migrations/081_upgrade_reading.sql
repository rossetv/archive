-- The release of papers that wait only for a date they do not have.
-- It holds a row until that is done.
CREATE TABLE date_release_due (due INTEGER PRIMARY KEY);
INSERT INTO date_release_due SELECT 1 WHERE EXISTS (SELECT 1 FROM documents);
