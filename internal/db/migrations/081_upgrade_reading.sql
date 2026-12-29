-- What is owed once to the papers filed before this version.

-- The PDFs still to be looked at for notes, stamps and filled fields, which were
-- neither shown nor read. A row goes once its file has been looked at.
CREATE TABLE notes_unchecked (
    document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE
);
INSERT INTO notes_unchecked SELECT id FROM documents WHERE mime = 'application/pdf';

-- The release of papers that wait only for a date they do not have.
-- It holds a row until that is done.
CREATE TABLE date_release_due (due INTEGER PRIMARY KEY);
INSERT INTO date_release_due SELECT 1 WHERE EXISTS (SELECT 1 FROM documents);
