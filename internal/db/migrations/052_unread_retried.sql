-- A person has had a document's unread pages read again, so Retry all leaves it alone.
ALTER TABLE documents ADD COLUMN unread_retried INTEGER NOT NULL DEFAULT 0;
