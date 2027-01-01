-- The details of a paper that Archive guessed. One that nobody has set by hand since is a guess.
CREATE TABLE document_guessed (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    PRIMARY KEY (document_id, key)
) WITHOUT ROWID;
