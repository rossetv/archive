-- doubt marks a document waiting because the AI was unsure of its details. It
-- ends when the document leaves that state or waits for another reason.
ALTER TABLE documents ADD COLUMN doubt INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER documents_doubt_ends AFTER UPDATE OF status, reason ON documents
WHEN NEW.doubt <> 0 AND (NEW.status <> 'needs_look' OR NEW.reason <> OLD.reason)
BEGIN
    UPDATE documents SET doubt = 0 WHERE id = NEW.id;
END;
