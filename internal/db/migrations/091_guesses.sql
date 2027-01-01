-- Which details of a paper Archive was unsure of. One marked "guessed" that nobody set by hand is a guess.
CREATE TABLE document_guessed (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('guessed', 'empty')),
    PRIMARY KEY (document_id, key)
) WITHOUT ROWID;
