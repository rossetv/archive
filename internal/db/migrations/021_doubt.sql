-- doubt marks a document waiting because the AI was unsure of its details. It
-- ends when the document leaves that state or waits for another reason.
ALTER TABLE documents ADD COLUMN doubt INTEGER NOT NULL DEFAULT 0;

-- Those already waiting are marked too, unless the reason is one of a failed reading
-- or AI call, or work is still queued for them.
UPDATE documents SET doubt = 1
WHERE status = 'needs_look' AND step = 'retry' AND ai_blocked = 0
    AND reason NOT IN ('No text to classify', 'No text could be read', 'This file could not be read',
        'Processing failed after several tries', 'Processing was interrupted', 'could not build the AI request')
    AND reason NOT GLOB 'Page [0-9]*could not be read'
    AND reason NOT GLOB 'Pages [0-9]*could not be read'
    AND reason NOT LIKE '%AI provider%'
    AND reason NOT LIKE 'OpenAI %'
    AND reason NOT LIKE 'Anthropic %'
    AND reason NOT LIKE 'the model%'
    AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.document_id = documents.id AND j.state IN ('queued', 'running'));

CREATE TRIGGER documents_doubt_ends AFTER UPDATE OF status, reason ON documents
WHEN NEW.doubt <> 0 AND (NEW.status <> 'needs_look' OR NEW.reason <> OLD.reason)
BEGIN
    UPDATE documents SET doubt = 0 WHERE id = NEW.id;
END;
