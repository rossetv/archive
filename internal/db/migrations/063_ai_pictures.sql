-- How many page pictures of the document have been sent to the AI, and the history entry of the
-- person's request to read it again that the count began at.
ALTER TABLE documents ADD COLUMN ai_pictures INTEGER NOT NULL DEFAULT 0;
ALTER TABLE documents ADD COLUMN ai_pictures_since INTEGER NOT NULL DEFAULT 0;
