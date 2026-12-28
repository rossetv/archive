-- prep is how a vector's text was made ready: a vector of an older kind stays in
-- use until its document is embedded again.
ALTER TABLE embeddings ADD COLUMN prep INTEGER NOT NULL DEFAULT 1;

-- The sentences of a document, one of which search by meaning may quote. line
-- is a hash of the sentence without its figures, to tell how many senders use it.
CREATE TABLE passages (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    n           INTEGER NOT NULL,
    page        INTEGER NOT NULL,
    model       TEXT NOT NULL,
    line        INTEGER NOT NULL,
    text        TEXT NOT NULL,
    scale       REAL NOT NULL,
    vec         BLOB NOT NULL,
    PRIMARY KEY (document_id, n)
) WITHOUT ROWID;
CREATE INDEX passages_line ON passages(line);

CREATE VIRTUAL TABLE fts_words USING fts5vocab(fts, 'row');
