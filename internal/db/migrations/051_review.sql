-- Why a message is held, and when an admin dropped it; a dropped one is kept a
-- while so that the drop can be undone.
ALTER TABLE held_mail ADD COLUMN reason TEXT NOT NULL DEFAULT '';
ALTER TABLE held_mail ADD COLUMN dropped_at INTEGER;
-- What the AI was unsure of, as JSON; read only while the document waits.
ALTER TABLE documents ADD COLUMN doubts TEXT NOT NULL DEFAULT '';
