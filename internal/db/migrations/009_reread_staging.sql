-- A forced re-read of a document's pages: the marker says one is pending until
-- it succeeds, and the staged pages are the ones already read, held back until
-- every page is in so the old text stays meanwhile.
CREATE TABLE reread (
    document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
    started_at  INTEGER NOT NULL
);
CREATE TABLE reread_pages (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    page        INTEGER NOT NULL CHECK (page >= 1),
    text        TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (document_id, page)
) WITHOUT ROWID;
