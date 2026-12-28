-- A document names any number of people, as it carries any number of tags. The history of a
-- document's person becomes the history of a list too, so that a change made before is undone
-- like one made since.
CREATE TABLE document_people (
    document_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
    person_id   INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
    PRIMARY KEY (document_id, person_id)
) WITHOUT ROWID;
CREATE INDEX document_people_person ON document_people(person_id);
INSERT INTO document_people SELECT id, person_id FROM documents WHERE person_id IS NOT NULL;
UPDATE history SET
    old = CASE WHEN old IS NULL THEN '[]' WHEN json_type(old) = 'object' THEN '[' || old || ']' ELSE old END,
    new = CASE WHEN new IS NULL THEN '[]' WHEN json_type(new) = 'object' THEN '[' || new || ']' ELSE new END
WHERE field = 'person';
DROP INDEX documents_person;
DROP INDEX documents_facets;
ALTER TABLE documents DROP COLUMN person_id;
CREATE INDEX documents_facets ON documents(trashed_at, status, collection_id, type_id, sender_id, doc_date, owner_id, awaiting_rules, created_at);
