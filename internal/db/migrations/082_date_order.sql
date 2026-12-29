-- What a person answered about a date in figures that reads two ways, as 04/02/2022 does.
-- It holds for the papers of the sender the paper is from, printed in the same form. asked is 0
-- for a date put right with no question asked, which counts only against other answers.
CREATE TABLE date_answers (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    form        TEXT NOT NULL, -- the line the date is printed on, without its figures
    day_first   INTEGER NOT NULL CHECK (day_first IN (0, 1)),
    asked       INTEGER NOT NULL CHECK (asked IN (0, 1)),
    batch       TEXT NOT NULL, -- of the answer in the history, and of the papers filed with it
    UNIQUE (document_id, day_first)
);
CREATE INDEX date_answers_form  ON date_answers(form);
CREATE INDEX date_answers_batch ON date_answers(batch);

-- Undone on another paper it filed, an answer files no more, but the paper it was given on still speaks against an opposite one.
-- That paper holds an entry about its date, or, where the date was only accepted, one about what was put right along with it.
CREATE TRIGGER date_answers_undone AFTER UPDATE OF undone_at ON history
WHEN NEW.undone_at IS NOT NULL AND NEW.batch IS NOT NULL
BEGIN
    UPDATE date_answers SET asked = 0 WHERE batch = NEW.batch AND document_id <> NEW.document_id;
    DELETE FROM date_answers WHERE batch = NEW.batch AND document_id = NEW.document_id AND NOT EXISTS (SELECT 1 FROM history
        WHERE batch = NEW.batch AND document_id = NEW.document_id AND field IN ('date', 'confirmed') AND undone_at IS NULL);
END;

-- An answer that goes with its paper may be the one that spoke against the others, so the form is asked about anew.
CREATE TRIGGER date_answers_gone BEFORE DELETE ON documents
BEGIN
    DELETE FROM date_answers WHERE form IN (SELECT form FROM date_answers WHERE document_id = OLD.id)
        AND document_id IN (SELECT id FROM documents WHERE sender_id IS OLD.sender_id);
END;

-- Why a paper was filed without a person being asked about it, told with the entry.
ALTER TABLE history ADD COLUMN note TEXT;

-- The papers waiting now that may show the order themselves. Each goes from here once it was looked at.
CREATE TABLE date_order_due (document_id INTEGER PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE);
INSERT INTO date_order_due SELECT id FROM documents WHERE status = 'needs_look' AND doubt = 1;
