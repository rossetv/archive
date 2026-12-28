-- A new document a plain-language collection rule could still claim is not shared through its collection until it is filed.
ALTER TABLE documents ADD COLUMN awaiting_rules INTEGER NOT NULL DEFAULT 0;

CREATE TRIGGER documents_moved AFTER UPDATE OF collection_id ON documents WHEN NEW.awaiting_rules = 1
BEGIN
    UPDATE documents SET awaiting_rules = 0 WHERE id = NEW.id;
END;
