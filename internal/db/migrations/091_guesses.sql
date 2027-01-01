-- The details of a paper that Archive guessed. One that nobody has set by hand since is a guess.
CREATE TABLE document_guessed (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    PRIMARY KEY (document_id, key)
) WITHOUT ROWID;

-- Whether what the detail held before the entry was a guess, for its undo; a 'confirmed' one
-- speaks of the date. An entry is written before document_guessed is changed.
ALTER TABLE history ADD COLUMN was_guess INTEGER CHECK (was_guess IN (0, 1));
CREATE TRIGGER history_was_guess AFTER INSERT ON history
WHEN NEW.was_guess IS NULL AND EXISTS (SELECT 1 FROM document_guessed WHERE document_id = NEW.document_id
    AND key = CASE NEW.field WHEN 'tags' THEN 'tag' WHEN 'confirmed' THEN 'date' ELSE NEW.field END)
BEGIN
    UPDATE history SET was_guess = 1 WHERE id = NEW.id;
END;
