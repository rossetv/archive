-- How long the PDF engine has worked on reading the document, in milliseconds, since the same
-- request as ai_pictures counts from.
ALTER TABLE documents ADD COLUMN engine_ms INTEGER NOT NULL DEFAULT 0;
