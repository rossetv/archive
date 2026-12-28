-- A person's agreement that a paper Claude moved to the Trash may go; only such a paper holds one.
ALTER TABLE documents ADD COLUMN agreed_at INTEGER CHECK (agreed_at IS NULL OR (trashed_at IS NOT NULL AND trashed_via_claude = 1));
ALTER TABLE documents ADD COLUMN agreed_by INTEGER REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX documents_agreed_by ON documents(agreed_by);
