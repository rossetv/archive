-- Set when a document has more text than is kept of it.
ALTER TABLE documents ADD COLUMN text_cut INTEGER NOT NULL DEFAULT 0;
